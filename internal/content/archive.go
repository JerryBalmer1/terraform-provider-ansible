package content

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
)

func (f *Fetcher) tarball(ctx context.Context, src Source, stage string, res *Result) error {
	archive, sum, cleanup, err := f.fetchArchive(ctx, src.URI)
	if err != nil {
		return err
	}
	defer cleanup()
	if want := normaliseSHA(src.SHA256); want != "" && want != sum {
		return fmt.Errorf("tarball %s: sha256 is %s, expected %s", src.URI, sum, want)
	}
	res.ResolvedRef = "sha256:" + sum
	return extractInto(archive, src.Subdir, stage, true, res)
}

func normaliseSHA(s string) string {
	return strings.ToLower(strings.TrimPrefix(strings.TrimSpace(s), "sha256:"))
}

// fetchArchive returns a local file holding the archive and its sha256.
func (f *Fetcher) fetchArchive(ctx context.Context, uri string) (string, string, func(), error) {
	noop := func() {}
	if !strings.HasPrefix(uri, "http://") && !strings.HasPrefix(uri, "https://") {
		p := strings.TrimPrefix(uri, "file://")
		sum, err := fileSHA(p)
		return p, sum, noop, err
	}
	tmp, err := os.CreateTemp("", "tfpa-archive-")
	if err != nil {
		return "", "", noop, err
	}
	cleanup := func() { tmp.Close(); os.Remove(tmp.Name()) }
	if err := f.download(ctx, uri, tmp); err != nil {
		cleanup()
		return "", "", noop, err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return "", "", noop, err
	}
	sum, err := fileSHA(tmp.Name())
	if err != nil {
		cleanup()
		return "", "", noop, err
	}
	return tmp.Name(), sum, cleanup, nil
}

func (f *Fetcher) download(ctx context.Context, uri string, w io.Writer) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, nil)
	if err != nil {
		return err
	}
	resp, err := f.client().Do(req)
	if err != nil {
		return fmt.Errorf("download %s: %w", uri, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: HTTP %s", uri, resp.Status)
	}
	_, err = io.Copy(w, resp.Body)
	return err
}

func fileSHA(p string) (string, error) {
	fh, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer fh.Close()
	h := sha256.New()
	if _, err := io.Copy(h, fh); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// extractInto unpacks a tar or tar.gz archive. With stripSingleRoot, an
// archive whose entries all sit under one top-level directory (as GitHub
// archives do) is unpacked from inside that directory. subdir then selects
// a directory inside the result.
func extractInto(archive, subdir, stage string, stripSingleRoot bool, res *Result) error {
	tmp, err := os.MkdirTemp(filepath.Dir(stage), ".extract-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	fh, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer fh.Close()
	br := bufio.NewReader(fh)
	var r io.Reader = br
	if magic, _ := br.Peek(2); len(magic) == 2 && magic[0] == 0x1f && magic[1] == 0x8b {
		gz, err := gzip.NewReader(br)
		if err != nil {
			return err
		}
		defer gz.Close()
		r = gz
	}
	tr := tar.NewReader(r)
	tops := map[string]bool{}
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read archive: %w", err)
		}
		name := path.Clean(strings.TrimPrefix(strings.ReplaceAll(h.Name, "\\", "/"), "./"))
		if name == "." || name == "pax_global_header" {
			continue
		}
		if path.IsAbs(name) || hasDotDotPart(name) || (len(name) > 1 && name[1] == ':') {
			return fmt.Errorf("archive entry %q escapes the destination", h.Name)
		}
		top := strings.SplitN(name, "/", 2)[0]
		switch h.Typeflag {
		case tar.TypeDir:
			tops[top+"/"] = true
			if err := os.MkdirAll(filepath.Join(tmp, filepath.FromSlash(name)), 0o755); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA: //nolint:staticcheck // TypeRegA: pre-POSIX archives still in the wild
			if strings.Contains(name, "/") {
				tops[top+"/"] = true
			} else {
				tops[top] = true
			}
			mode := os.FileMode(0o644)
			if h.FileInfo().Mode()&0o111 != 0 {
				mode = 0o755
			}
			if err := writeFile(filepath.Join(tmp, filepath.FromSlash(name)), tr, mode); err != nil {
				return err
			}
		default:
			res.Skipped = append(res.Skipped, name)
		}
	}
	root := tmp
	if stripSingleRoot && len(tops) == 1 {
		for t := range tops {
			if strings.HasSuffix(t, "/") {
				root = filepath.Join(tmp, strings.TrimSuffix(t, "/"))
			}
		}
	}
	if sd := cleanSubdir(subdir); sd != "" {
		root = filepath.Join(root, filepath.FromSlash(sd))
		if st, err := os.Stat(root); err != nil || !st.IsDir() {
			return fmt.Errorf("subdir %q not found in archive", sd)
		}
	}
	return copyTree(root, stage, &Result{})
}

// ---------------------------------------------------------------------------
// Galaxy v3

type galaxyVersion struct {
	Version     string `json:"version"`
	DownloadURL string `json:"download_url"`
	Artifact    struct {
		SHA256   string `json:"sha256"`
		Filename string `json:"filename"`
	} `json:"artifact"`
}

type galaxyCollection struct {
	HighestVersion struct {
		Version string `json:"version"`
	} `json:"highest_version"`
}

// galaxy downloads one collection artifact through the Galaxy v3 API
// (published distribution), verifies the sha256 the server publishes and
// unpacks it. Only anonymous access is implemented.
func (f *Fetcher) galaxy(ctx context.Context, src Source, stage string, res *Result) error {
	ns, name, ok := strings.Cut(src.URI, ".")
	if !ok || ns == "" || name == "" || strings.Contains(name, ".") {
		return fmt.Errorf("galaxy uri %q must be a collection name namespace.name", src.URI)
	}
	server := src.Server
	if server == "" {
		server = DefaultGalaxyServer
	}
	if !strings.HasSuffix(server, "/") {
		server += "/"
	}
	base, err := url.Parse(server)
	if err != nil {
		return fmt.Errorf("galaxy server %q: %w", server, err)
	}
	index := base.JoinPath("v3/plugin/ansible/content/published/collections/index", ns, name).String() + "/"
	version := src.Ref
	if version == "" {
		var c galaxyCollection
		if err := f.getJSON(ctx, index, &c); err != nil {
			return err
		}
		version = c.HighestVersion.Version
		if version == "" {
			return fmt.Errorf("galaxy: %s has no highest_version", src.URI)
		}
	}
	var v galaxyVersion
	if err := f.getJSON(ctx, index+"versions/"+url.PathEscape(version)+"/", &v); err != nil {
		return err
	}
	if v.DownloadURL == "" {
		return fmt.Errorf("galaxy: %s %s has no download_url", src.URI, version)
	}
	dl, err := base.Parse(v.DownloadURL)
	if err != nil {
		return err
	}
	archive, sum, cleanup, err := f.fetchArchive(ctx, dl.String())
	if err != nil {
		return err
	}
	defer cleanup()
	if want := normaliseSHA(v.Artifact.SHA256); want != "" && want != sum {
		return fmt.Errorf("galaxy: %s %s artifact sha256 is %s, server says %s", src.URI, version, sum, want)
	}
	if want := normaliseSHA(src.SHA256); want != "" && want != sum {
		return fmt.Errorf("galaxy: %s %s artifact sha256 is %s, expected %s", src.URI, version, sum, want)
	}
	res.ResolvedRef = v.Version
	if res.ResolvedRef == "" {
		res.ResolvedRef = version
	}
	return extractInto(archive, src.Subdir, stage, false, res)
}

func (f *Fetcher) getJSON(ctx context.Context, u string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := f.client().Do(req)
	if err != nil {
		return fmt.Errorf("galaxy: GET %s: %w", u, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("galaxy: GET %s: HTTP %s", u, resp.Status)
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("galaxy: GET %s: %w", u, err)
	}
	return nil
}
