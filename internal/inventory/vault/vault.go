// Package vault is a pure-Go implementation of the Ansible Vault 1.1/1.2
// AES256 envelope. It needs no ansible binary and never writes plaintext or
// passwords to disk.
//
// Format (ansible/parsing/vault/__init__.py, VaultAES256):
//
//	$ANSIBLE_VAULT;1.1;AES256            (or 1.2;AES256;<vault_id>)
//	<hex(body)> wrapped at 80 columns
//
// where body = hex(salt) "\n" hex(hmac) "\n" hex(ciphertext). The key
// material is PBKDF2-HMAC-SHA256(password, salt, 10000 iterations, 80 bytes):
// bytes 0-31 are the AES-256 key, 32-63 the HMAC-SHA256 key, 64-79 the CTR
// IV. The plaintext is PKCS#7 padded to the AES block size before AES-CTR
// encryption, and the HMAC covers the ciphertext.
package vault

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

const (
	headerPrefix = "$ANSIBLE_VAULT"
	cipherName   = "AES256"
	iterations   = 10000
	keyLen       = 32
	saltLen      = 32
	lineWidth    = 80
)

// Errors returned by Decrypt. ErrHMAC is returned for a wrong password as
// well as for tampered data; Ansible cannot tell the two apart either.
var (
	ErrNotVault        = errors.New("content is not an Ansible Vault envelope (missing $ANSIBLE_VAULT header)")
	ErrHMAC            = errors.New("HMAC verification failed: wrong vault password or corrupted data")
	ErrEmptyPassword   = errors.New("vault password is empty")
	ErrUnsupported     = errors.New("unsupported vault format")
	ErrMalformedVault  = errors.New("malformed vault payload")
	errInvalidPadding  = errors.New("invalid PKCS#7 padding")
	errInvalidVaultID  = errors.New("vault id must not contain ';' or whitespace")
	defaultFormatVer11 = "1.1"
)

// Envelope is a parsed vault header plus the raw hex payload.
type Envelope struct {
	Version string // "1.1" or "1.2"
	Cipher  string // "AES256"
	VaultID string // set for 1.2 only
	payload string // hex text with whitespace removed
}

// IsEncrypted reports whether data looks like a vault envelope (after the
// same normalisation Decrypt applies).
func IsEncrypted(data []byte) bool {
	return strings.HasPrefix(normalize(string(data)), headerPrefix)
}

// normalize strips a leading `!vault |` YAML tag, surrounding whitespace and
// per-line indentation, so an `encrypt_string` block can be pasted as is.
func normalize(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "!vault") {
		s = strings.TrimSpace(strings.TrimPrefix(s, "!vault"))
		s = strings.TrimSpace(strings.TrimPrefix(s, "|"))
	}
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if l != "" {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// Parse splits a vault envelope into header fields and payload.
func Parse(data []byte) (*Envelope, error) {
	s := normalize(string(data))
	if !strings.HasPrefix(s, headerPrefix) {
		return nil, ErrNotVault
	}
	header, body, _ := strings.Cut(s, "\n")
	parts := strings.Split(strings.TrimSpace(header), ";")
	if len(parts) < 3 {
		return nil, fmt.Errorf("%w: header %q", ErrMalformedVault, header)
	}
	env := &Envelope{Version: parts[1], Cipher: strings.TrimSpace(parts[2])}
	switch env.Version {
	case "1.1", "1.0":
		if len(parts) != 3 {
			return nil, fmt.Errorf("%w: header %q", ErrMalformedVault, header)
		}
	case "1.2":
		if len(parts) != 4 {
			return nil, fmt.Errorf("%w: 1.2 header must carry a vault id: %q", ErrMalformedVault, header)
		}
		env.VaultID = strings.TrimSpace(parts[3])
	default:
		return nil, fmt.Errorf("%w: version %q", ErrUnsupported, env.Version)
	}
	if env.Cipher != cipherName {
		return nil, fmt.Errorf("%w: cipher %q (only AES256 is supported)", ErrUnsupported, env.Cipher)
	}
	env.payload = strings.Join(strings.Fields(body), "")
	if env.payload == "" {
		return nil, fmt.Errorf("%w: empty payload", ErrMalformedVault)
	}
	return env, nil
}

// Decrypt decrypts a vault envelope with password. The vault id in a 1.2
// header is informational: like ansible with a single secret (and the
// default DEFAULT_VAULT_ID_MATCH=false), the password is tried regardless.
func Decrypt(data, password []byte) ([]byte, error) {
	env, err := Parse(data)
	if err != nil {
		return nil, err
	}
	return env.Decrypt(password)
}

// Decrypt decrypts the envelope payload.
func (e *Envelope) Decrypt(password []byte) ([]byte, error) {
	if len(password) == 0 {
		return nil, ErrEmptyPassword
	}
	inner, err := hex.DecodeString(e.payload)
	if err != nil {
		return nil, fmt.Errorf("%w: outer hex: %w", ErrMalformedVault, err)
	}
	fields := strings.Split(strings.TrimSpace(string(inner)), "\n")
	if len(fields) != 3 {
		return nil, fmt.Errorf("%w: expected salt, hmac and ciphertext, got %d fields", ErrMalformedVault, len(fields))
	}
	salt, err1 := hex.DecodeString(strings.TrimSpace(fields[0]))
	mac, err2 := hex.DecodeString(strings.TrimSpace(fields[1]))
	ct, err3 := hex.DecodeString(strings.TrimSpace(fields[2]))
	if err := errors.Join(err1, err2, err3); err != nil {
		return nil, fmt.Errorf("%w: inner hex: %w", ErrMalformedVault, err)
	}
	cKey, hKey, iv, err := deriveKeys(password, salt)
	if err != nil {
		return nil, err
	}
	h := hmac.New(sha256.New, hKey)
	h.Write(ct)
	if !hmac.Equal(h.Sum(nil), mac) {
		return nil, ErrHMAC
	}
	block, err := aes.NewCipher(cKey)
	if err != nil {
		return nil, err
	}
	pt := make([]byte, len(ct))
	cipher.NewCTR(block, iv).XORKeyStream(pt, ct)
	return pkcs7Unpad(pt, aes.BlockSize)
}

// EncryptOptions controls Encrypt. A zero value produces a 1.1 envelope.
type EncryptOptions struct {
	// VaultID produces a 1.2 header ($ANSIBLE_VAULT;1.2;AES256;<id>) when set.
	VaultID string
	// Salt overrides the random 32-byte salt (tests only).
	Salt []byte
}

// Encrypt produces an envelope byte-compatible with `ansible-vault encrypt`
// (including the trailing newline).
func Encrypt(plaintext, password []byte, opts EncryptOptions) ([]byte, error) {
	if len(password) == 0 {
		return nil, ErrEmptyPassword
	}
	if strings.ContainsAny(opts.VaultID, "; \t\r\n") {
		return nil, errInvalidVaultID
	}
	salt := opts.Salt
	if salt == nil {
		salt = make([]byte, saltLen)
		if _, err := rand.Read(salt); err != nil {
			return nil, err
		}
	}
	cKey, hKey, iv, err := deriveKeys(password, salt)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(cKey)
	if err != nil {
		return nil, err
	}
	padded := pkcs7Pad(plaintext, aes.BlockSize)
	ct := make([]byte, len(padded))
	cipher.NewCTR(block, iv).XORKeyStream(ct, padded)
	h := hmac.New(sha256.New, hKey)
	h.Write(ct)

	inner := hex.EncodeToString(salt) + "\n" + hex.EncodeToString(h.Sum(nil)) + "\n" + hex.EncodeToString(ct)
	outer := hex.EncodeToString([]byte(inner))

	var b bytes.Buffer
	if opts.VaultID != "" {
		fmt.Fprintf(&b, "%s;1.2;%s;%s\n", headerPrefix, cipherName, opts.VaultID)
	} else {
		fmt.Fprintf(&b, "%s;%s;%s\n", headerPrefix, defaultFormatVer11, cipherName)
	}
	for i := 0; i < len(outer); i += lineWidth {
		end := min(i+lineWidth, len(outer))
		b.WriteString(outer[i:end])
		b.WriteByte('\n')
	}
	return b.Bytes(), nil
}

func deriveKeys(password, salt []byte) (cKey, hKey, iv []byte, err error) {
	dk, err := pbkdf2.Key(sha256.New, string(password), salt, iterations, 2*keyLen+aes.BlockSize)
	if err != nil {
		return nil, nil, nil, err
	}
	return dk[:keyLen], dk[keyLen : 2*keyLen], dk[2*keyLen:], nil
}

func pkcs7Pad(b []byte, size int) []byte {
	n := size - len(b)%size
	return append(append([]byte{}, b...), bytes.Repeat([]byte{byte(n)}, n)...)
}

func pkcs7Unpad(b []byte, size int) ([]byte, error) {
	if len(b) == 0 || len(b)%size != 0 {
		return nil, errInvalidPadding
	}
	n := int(b[len(b)-1])
	if n == 0 || n > size || n > len(b) {
		return nil, errInvalidPadding
	}
	for _, c := range b[len(b)-n:] {
		if int(c) != n {
			return nil, errInvalidPadding
		}
	}
	return b[:len(b)-n], nil
}

// ReadPasswordFile normalises the contents of a vault password file the way
// ansible's FileVaultSecret does (surrounding whitespace stripped).
func ReadPasswordFile(contents []byte) []byte {
	return bytes.TrimSpace(contents)
}
