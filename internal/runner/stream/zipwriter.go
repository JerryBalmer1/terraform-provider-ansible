package stream

import (
	"bytes"
	"compress/flate"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io/fs"
	"time"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/runner/datadir"
)

// This file writes zip archives laid out exactly like CPython's zipfile
// module does for ansible-runner's stream_dir (ZipFile(..., "w",
// ZIP_DEFLATED, allowZip64=True, strict_timestamps=False) + write() per
// path into a seekable temp file):
//
//   - local header: version needed 20, flags 0 (0x800 only for non-ASCII
//     names), no extra field, no data descriptor (sizes and CRC are in the
//     local header because the target is seekable)
//   - directories: name with trailing "/", method 0 (stored), CRC 0, sizes 0,
//     external attr (S_IFDIR|perm)<<16 | 0x10
//   - files: method 8 (deflate), external attr (S_IFREG|perm)<<16
//   - central directory: version made by 0x0314 (UNIX, 2.0), version
//     needed 20, internal attr 0, no extra, no comment
//   - end of central directory record without comment
//
// The only part that is not reproduced bit-for-bit is the deflate payload:
// CPython uses zlib's deflate at level 6 and Go's compress/flate is a
// different (equally valid) encoder. compressFunc is pluggable so tests can
// substitute the golden payloads and verify everything else byte-for-byte.

type compressFunc func([]byte) ([]byte, error)

func deflate(data []byte) ([]byte, error) {
	var buf bytes.Buffer
	w, err := flate.NewWriter(&buf, flate.DefaultCompression)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(data); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

const (
	zipVersion     = 20
	zipMadeBy      = 3<<8 | zipVersion
	zipFlagUTF8    = 0x800
	zipStore       = 0
	zipDeflate     = 8
	sIFDIR         = 0o040000
	sIFREG         = 0o100000
	msdosDirAttr   = 0x10
	zip64Threshold = (1 << 31) - 1 // CPython's ZIP64_LIMIT
)

var errZip64 = errors.New("stream: archive needs ZIP64, which this encoder does not write (file or archive larger than 2 GiB, or more than 65535 entries)")

type cdRecord struct {
	name      string
	flags     uint16
	method    uint16
	crc       uint32
	csize     uint32
	usize     uint32
	extAttr   uint32
	offset    uint32
	dosTime   uint16
	dosDate   uint16
	nameBytes []byte
}

// dosDateTime converts t (wall clock fields used as-is, like CPython's
// time.localtime under TZ=UTC) to MS-DOS date and time, clamping to the
// DOS range like strict_timestamps=False does.
func dosDateTime(t time.Time) (date, tm uint16) {
	y, mo, d := t.Date()
	h, mi, s := t.Clock()
	switch {
	case y < 1980:
		y, mo, d, h, mi, s = 1980, 1, 1, 0, 0, 0
	case y > 2107:
		y, mo, d, h, mi, s = 2107, 12, 31, 23, 59, 59
	}
	date = uint16((y-1980)<<9 | int(mo)<<5 | d)
	tm = uint16(h<<11 | mi<<5 | s/2)
	return date, tm
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// writeZip archives entries (in the given order) with the CPython layout.
func writeZip(entries []datadir.Entry, mtime time.Time, compress compressFunc) ([]byte, error) {
	if len(entries) > 0xffff {
		return nil, errZip64
	}
	var out bytes.Buffer
	date, tm := dosDateTime(mtime)
	records := make([]cdRecord, 0, len(entries))
	le := binary.LittleEndian

	for _, e := range entries {
		r := cdRecord{name: e.Path, dosDate: date, dosTime: tm}
		var payload []byte
		perm := uint32(e.Mode.Perm())
		if e.Mode&fs.ModeDir != 0 {
			r.name += "/"
			r.method = zipStore
			r.extAttr = (sIFDIR|perm)<<16 | msdosDirAttr
		} else {
			if float64(len(e.Data))*1.05 > zip64Threshold {
				return nil, errZip64
			}
			c, err := compress(e.Data)
			if err != nil {
				return nil, fmt.Errorf("stream: compress %s: %w", e.Path, err)
			}
			payload = c
			r.method = zipDeflate
			r.crc = crc32.ChecksumIEEE(e.Data)
			r.csize = uint32(len(c))
			r.usize = uint32(len(e.Data))
			r.extAttr = (sIFREG | perm) << 16
		}
		if !isASCII(r.name) {
			r.flags |= zipFlagUTF8
		}
		r.nameBytes = []byte(r.name)
		if len(r.nameBytes) > 0xffff {
			return nil, fmt.Errorf("stream: path too long: %s", e.Path)
		}
		if out.Len() > zip64Threshold {
			return nil, errZip64
		}
		r.offset = uint32(out.Len())

		var h [30]byte
		le.PutUint32(h[0:], 0x04034b50)
		le.PutUint16(h[4:], zipVersion)
		le.PutUint16(h[6:], r.flags)
		le.PutUint16(h[8:], r.method)
		le.PutUint16(h[10:], r.dosTime)
		le.PutUint16(h[12:], r.dosDate)
		le.PutUint32(h[14:], r.crc)
		le.PutUint32(h[18:], r.csize)
		le.PutUint32(h[22:], r.usize)
		le.PutUint16(h[26:], uint16(len(r.nameBytes)))
		le.PutUint16(h[28:], 0)
		out.Write(h[:])
		out.Write(r.nameBytes)
		out.Write(payload)
		records = append(records, r)
	}

	cdStart := out.Len()
	if cdStart > zip64Threshold {
		return nil, errZip64
	}
	for _, r := range records {
		var h [46]byte
		le.PutUint32(h[0:], 0x02014b50)
		le.PutUint16(h[4:], zipMadeBy)
		le.PutUint16(h[6:], zipVersion)
		le.PutUint16(h[8:], r.flags)
		le.PutUint16(h[10:], r.method)
		le.PutUint16(h[12:], r.dosTime)
		le.PutUint16(h[14:], r.dosDate)
		le.PutUint32(h[16:], r.crc)
		le.PutUint32(h[20:], r.csize)
		le.PutUint32(h[24:], r.usize)
		le.PutUint16(h[28:], uint16(len(r.nameBytes)))
		le.PutUint16(h[30:], 0) // extra
		le.PutUint16(h[32:], 0) // comment
		le.PutUint16(h[34:], 0) // disk number start
		le.PutUint16(h[36:], 0) // internal attr
		le.PutUint32(h[38:], r.extAttr)
		le.PutUint32(h[42:], r.offset)
		out.Write(h[:])
		out.Write(r.nameBytes)
	}
	cdSize := out.Len() - cdStart

	var eocd [22]byte
	le.PutUint32(eocd[0:], 0x06054b50)
	le.PutUint16(eocd[8:], uint16(len(records)))
	le.PutUint16(eocd[10:], uint16(len(records)))
	le.PutUint32(eocd[12:], uint32(cdSize))
	le.PutUint32(eocd[16:], uint32(cdStart))
	out.Write(eocd[:])
	return out.Bytes(), nil
}
