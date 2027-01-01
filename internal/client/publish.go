package client

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"os"
	"path/filepath"
	"time"
)

// Meta is what a publish says about a bot: free-text labels and its
// fingerprint, which the server checks against the files. The coach is
// the signed-in account's, which the server knows from the token.
type Meta struct {
	Name        string `json:"name"`
	Version     string `json:"version"`
	Fingerprint string `json:"fingerprint"`
	// MemoryPeak is the most wasm memory the bot held when publish measured
	// it, in bytes; 0, not sent, if it wasn't measured.
	MemoryPeak int64 `json:"memory_peak,omitempty"`
}

// ErrBadReceipt is wrapped by Publish's error when the server answered a
// publish with success but its answer can't be read as the bot's entry: the
// bot may or may not be filed.
var ErrBadReceipt = errors.New("the server's answer to the publish is not the bot's entry")

// ErrAnswerLost is wrapped, with ErrUnreachable, by Publish's error when the
// whole bot was sent and the connection then failed before the server's
// answer was read: the bot may or may not be filed. (When the bot was not
// all sent, the error is ErrUnreachable alone: it was not filed.)
var ErrAnswerLost = errors.New("the bot was sent, but the server's answer to it was lost")

// PublishedError is the server's refusal of a bot it holds already. Existing
// is the earlier publish's entry; Retired says that bot has been retired,
// so it is out of the pool and stays unpublishable.
type PublishedError struct {
	Existing Entry
	Retired  bool
	Err      *Error // the refusal as the server sent it
}

func (e *PublishedError) Error() string { return e.Err.Error() }
func (e *PublishedError) Unwrap() error { return e.Err }

// Published is the server's answer to a bot filed: its pool entry, and
// the coach's bots of its name the server retired as it filed it (the
// newest first; none from a server that predates that).
type Published struct {
	Entry
	RetiredBots []Entry `json:"retired_bots"`
}

// Publish uploads the bot at wasmPath with its data folder dataDir ("" for
// none) and returns its pool entry and what it retired. The data goes as a tar of the folder
// (WriteDataTar), so the server finds the fingerprint meta names. A bot the
// server holds already is a *PublishedError; any other refusal an *Error.
func (c *Client) Publish(ctx context.Context, meta Meta, wasmPath, dataDir string) (Published, error) {
	const op = "POST /v1/bots"
	wasm, err := os.Open(wasmPath)
	if err != nil {
		return Published{}, err
	}
	defer wasm.Close()
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	local := make(chan error, 1) // the upload body's own failure: a file, not the network
	go func() {
		err := writeParts(mw, meta, wasm, dataDir)
		local <- err
		pw.CloseWithError(err)
	}()
	resp, err := c.do(ctx, op, http.MethodPost, "/v1/bots", mw.FormDataContentType(), pr)
	pr.Close()
	// lerr is nil only once the transport has taken the whole upload: from
	// then on a broken connection may have lost the answer to a bot filed.
	lerr := <-local
	if lerr != nil && !errors.Is(lerr, io.ErrClosedPipe) {
		if resp != nil {
			resp.Body.Close()
		}
		return Published{}, fmt.Errorf("sending the bot: %w", lerr)
	}
	sent := lerr == nil
	lost := func(err error) error {
		var redirect *redirectError
		if sent && (errors.Is(err, ErrUnreachable) || errors.As(err, &redirect)) {
			return fmt.Errorf("%w: %w", ErrAnswerLost, err)
		}
		return err
	}
	var refused *Error
	if errors.As(err, &refused) && refused.Status == http.StatusConflict {
		var said struct {
			Existing *Entry `json:"existing"`
			Retired  bool   `json:"retired"`
		}
		if json.Unmarshal(refused.Body, &said) == nil && said.Existing != nil {
			return Published{}, &PublishedError{Existing: *said.Existing, Retired: said.Retired, Err: refused}
		}
		return Published{}, &PublishedError{Existing: Entry{Fingerprint: meta.Fingerprint}, Retired: said.Retired, Err: refused}
	}
	if err != nil {
		return Published{}, lost(err)
	}
	defer resp.Body.Close()
	var e Published
	if err := decode(op, resp.Body, maxReply, &e); err != nil {
		if errors.Is(err, ErrUnreachable) {
			return Published{}, lost(err)
		}
		return Published{}, fmt.Errorf("%w: %v", ErrBadReceipt, err)
	}
	if e.Fingerprint != meta.Fingerprint {
		return Published{}, fmt.Errorf("%w: %s: it names fingerprint %q, not %s", ErrBadReceipt, op, e.Fingerprint, meta.Fingerprint)
	}
	return e, nil
}

// writeParts writes the publish's three parts: meta, wasm, data.tar.
func writeParts(mw *multipart.Writer, meta Meta, wasm io.Reader, dataDir string) error {
	m, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	parts := []struct {
		name, file, typ string
		write           func(io.Writer) error
	}{
		{"meta", "", "application/json", func(w io.Writer) error { _, err := w.Write(m); return err }},
		{"wasm", "bot.wasm", "application/wasm", func(w io.Writer) error { _, err := io.Copy(w, wasm); return err }},
		{"data.tar", "data.tar", "application/x-tar", func(w io.Writer) error { return WriteDataTar(w, dataDir) }},
	}
	for _, p := range parts {
		h := textproto.MIMEHeader{}
		disp := fmt.Sprintf(`form-data; name=%q`, p.name)
		if p.file != "" {
			disp += fmt.Sprintf(`; filename=%q`, p.file)
		}
		h.Set("Content-Disposition", disp)
		h.Set("Content-Type", p.typ)
		w, err := mw.CreatePart(h)
		if err != nil {
			return err
		}
		if err := p.write(w); err != nil {
			return err
		}
	}
	return mw.Close()
}

// WriteDataTar writes the data folder dir ("" for none) to w as a tar: its
// regular files at their slash paths, in the walk's (lexical) order, with
// fixed modes and times, so the same folder always makes the same tar. A symlink or any
// other non-regular file is refused, as fingerprint.Dir refuses it.
func WriteDataTar(w io.Writer, dir string) error {
	tw := tar.NewWriter(w)
	if dir != "" {
		type file struct{ full, rel string }
		var files []file
		err := filepath.WalkDir(dir, func(full string, d fs.DirEntry, err error) error {
			switch {
			case err != nil:
				return err
			case d.IsDir():
				return nil
			case !d.Type().IsRegular():
				return fmt.Errorf("data %s: %s is not a regular file", dir, full)
			}
			rel, err := filepath.Rel(dir, full)
			files = append(files, file{full, filepath.ToSlash(rel)})
			return err
		})
		if err != nil {
			return err
		}
		for _, f := range files {
			if err := addFile(tw, f.full, f.rel); err != nil {
				return err
			}
		}
	}
	return tw.Close()
}

func addFile(tw *tar.Writer, full, name string) error {
	f, err := os.Open(full)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", full)
	}
	hd := &tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: fi.Size(), ModTime: time.Unix(0, 0), Format: tar.FormatPAX}
	if err := tw.WriteHeader(hd); err != nil {
		return err
	}
	if _, err := io.Copy(tw, f); err != nil {
		return fmt.Errorf("%s: %w", full, err) // a file that grew or shrank as it was read
	}
	return nil
}
