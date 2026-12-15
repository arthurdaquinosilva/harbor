package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"
	"sync"
	"time"
)

// File is one entry of a container's file system.
type File struct {
	Name     string
	Mode     fs.FileMode
	Size     int64
	Modified time.Time
	Link     string // where a symbolic link leads
	// Known is false when the engine was not asked about it, in a very
	// large directory: there is only a name.
	Known bool
}

// Dir is a directory's entries, sorted by name.
type Dir struct {
	Files []File
	// Partial is set when harbor stopped reading before the end.
	Partial bool
}

const (
	listMax     = 4 << 20   // bytes of names read from ls
	statMax     = 2000      // entries asked about, one request each
	archiveMax  = 256 << 20 // bytes of archive read to list a directory
	listTimeout = 10 * time.Second
)

func archivePath(id string) string { return "/containers/" + url.PathEscape(id) + "/archive" }

// StatFile is HEAD /containers/{id}/archive: what one path is. It works
// for stopped containers too, and does not follow a final link.
func (c *Client) StatFile(ctx context.Context, id, name string) (File, error) {
	resp, err := c.do(ctx, c.http, http.MethodHead, archivePath(id), url.Values{"path": {name}}, nil)
	if err != nil {
		var api *APIError
		if errors.As(err, &api) && api.Message == "" { // an answer to HEAD has no body to say why
			api.Message = "cannot read " + name
			if api.Status == http.StatusNotFound {
				api.Message = "no such file: " + name
			}
		}
		return File{}, err
	}
	resp.Body.Close()
	b, err := base64.StdEncoding.DecodeString(resp.Header.Get("X-Docker-Container-Path-Stat"))
	if err != nil {
		return File{}, fmt.Errorf("the engine's answer about %s: %w", name, err)
	}
	var st struct {
		Name       string
		Size       int64
		Mode       fs.FileMode
		Mtime      time.Time
		LinkTarget string
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return File{}, fmt.Errorf("the engine's answer about %s: %w", name, err)
	}
	f := File{Name: path.Base(name), Mode: st.Mode, Size: st.Size, Modified: st.Mtime, Known: true}
	if st.Mode&fs.ModeSymlink != 0 {
		f.Link = st.LinkTarget
	}
	return f, nil
}

// ListDir lists a directory of a container. The API has no request for
// it. Where the container runs and has an ls, harbor runs that for the
// names (docker exec, without a shell) and asks the engine about each.
// Otherwise it reads the directory's archive, which holds all that is
// below it, and stops at archiveMax.
func (c *Client) ListDir(ctx context.Context, id, dir string) (Dir, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*listTimeout)
	defer cancel()
	if names, partial, err := c.ls(ctx, id, dir); err == nil {
		d := Dir{Files: c.statAll(ctx, id, dir, names), Partial: partial}
		return d, nil
	}
	body, err := c.Archive(ctx, id, dir)
	if err != nil {
		return Dir{}, err
	}
	defer body.Close()
	return readDir(body, archiveMax)
}

// ls runs the container's own ls.
func (c *Client) ls(ctx context.Context, id, dir string) (names []string, partial bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, listTimeout)
	defer cancel()
	var created struct {
		ID string `json:"Id"`
	}
	// The slash makes ls follow dir when it is a link.
	cfg := ExecConfig{AttachStdout: true, AttachStderr: true, Cmd: []string{"ls", "-1A", "--", strings.TrimSuffix(dir, "/") + "/"}}
	if err := c.post(ctx, "/containers/"+url.PathEscape(id)+"/exec", nil, cfg, &created); err != nil {
		return nil, false, err
	}
	conn, err := c.hijack(ctx, "/exec/"+created.ID+"/start", map[string]any{"Detach": false, "Tty": false})
	if err != nil {
		return nil, false, err
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })() // reading does not know about ctx
	out, partial, err := readStdout(conn, listMax)
	if err != nil {
		return nil, false, err
	}
	if !partial {
		st, err := c.InspectExec(ctx, created.ID)
		if err != nil || st.Running || st.ExitCode != 0 {
			return nil, false, fmt.Errorf("ls failed (exit %d): %w", st.ExitCode, errors.Join(err, errors.ErrUnsupported))
		}
	}
	for _, n := range strings.Split(string(out), "\n") {
		if n != "" {
			names = append(names, n)
		}
	}
	return names, partial, nil
}

// readStdout reads the standard output of an exec without a TTY, whose
// frames say which stream each piece belongs to, up to limit bytes.
func readStdout(r io.Reader, limit int64) (out []byte, partial bool, err error) {
	var b bytes.Buffer
	var head [8]byte
	for {
		if _, err := io.ReadFull(r, head[:]); err == io.EOF {
			return b.Bytes(), false, nil
		} else if err != nil {
			return nil, false, err
		}
		n := int64(binary.BigEndian.Uint32(head[4:]))
		to := io.Writer(io.Discard)
		if head[0] == Stdout {
			if int64(b.Len())+n > limit {
				return b.Bytes(), true, nil
			}
			to = &b
		}
		if _, err := io.CopyN(to, r, n); err != nil {
			return nil, false, err
		}
	}
}

// statAll asks about each name, a few at a time.
func (c *Client) statAll(ctx context.Context, id, dir string, names []string) []File {
	ctx, cancel := context.WithTimeout(ctx, listTimeout)
	defer cancel()
	files := make([]File, len(names))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i, n := range names {
		files[i] = File{Name: n}
		if i >= statMax || ctx.Err() != nil {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			if f, err := c.StatFile(ctx, id, path.Join(dir, n)); err == nil {
				f.Name = n
				files[i] = f
			}
		}()
	}
	wg.Wait()
	sort.Slice(files, func(i, j int) bool { return files[i].Name < files[j].Name })
	return files
}

// readDir lists the directory an archive holds from the archive itself,
// reading at most limit bytes of it.
func readDir(from io.Reader, limit int64) (Dir, error) {
	r := &io.LimitedReader{R: from, N: limit}
	var d Dir
	seen := map[string]bool{}
	tr := tar.NewReader(r)
	root := ""
	for first := true; ; first = false {
		h, err := tr.Next()
		if err == io.EOF {
			d.Partial = r.N == 0 // a cut between two files looks like an end
			break
		}
		if err != nil {
			if first {
				return d, err
			}
			d.Partial = true // the limit, or an archive cut short
			break
		}
		name := strings.Trim(path.Clean("/"+h.Name), "/")
		if first {
			if h.Typeflag != tar.TypeDir {
				return d, errors.New("not a directory")
			}
			root = name // the directory itself, by its own name
			continue
		}
		if root != "" {
			name = strings.TrimPrefix(name, root+"/")
		}
		top, _, below := strings.Cut(name, "/")
		if top == "" || seen[top] {
			continue
		}
		seen[top] = true
		f := File{Name: top, Mode: fs.ModeDir | 0o755}
		if !below {
			f = File{Name: top, Mode: h.FileInfo().Mode(), Size: h.Size, Modified: h.ModTime, Known: true}
			if h.Typeflag == tar.TypeSymlink {
				f.Link = h.Linkname
			}
		}
		d.Files = append(d.Files, f)
	}
	sort.Slice(d.Files, func(i, j int) bool { return d.Files[i].Name < d.Files[j].Name })
	return d, nil
}

// Archive is GET /containers/{id}/archive: a path, and all that is below
// it, as a tar stream. The caller closes it.
func (c *Client) Archive(ctx context.Context, id, name string) (io.ReadCloser, error) {
	resp, err := c.do(ctx, c.stream, http.MethodGet, archivePath(id), url.Values{"path": {name}}, nil)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// OpenArchived reads the one file in an archive of a file: its contents
// end in an error when the archive is cut short. It closes archive when
// it is closed, or when it fails.
func OpenArchived(archive io.ReadCloser) (io.ReadCloser, error) {
	tr := tar.NewReader(archive)
	h, err := tr.Next()
	if err != nil {
		archive.Close()
		return nil, err
	}
	if h.Typeflag != tar.TypeReg {
		archive.Close()
		return nil, errors.New("not a regular file")
	}
	return struct {
		io.Reader
		io.Closer
	}{tr, archive}, nil
}
