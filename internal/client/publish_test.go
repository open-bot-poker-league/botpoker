package client

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/fingerprint"
	"github.com/open-bot-poker-league/botpoker/internal/testfs"
)

// publishBot writes a bot: a wasm and a data folder with nested files.
func publishBot(t *testing.T) (wasm, data string) {
	t.Helper()
	dir := t.TempDir()
	wasm = filepath.Join(dir, "bot.wasm")
	os.WriteFile(wasm, []byte("\x00asm module"), 0o644)
	data = filepath.Join(dir, "data")
	os.MkdirAll(filepath.Join(data, "deep", "er"), 0o755)
	os.MkdirAll(filepath.Join(data, "empty"), 0o755)
	os.WriteFile(filepath.Join(data, "deep", "er", "w.bin"), []byte("weights"), 0o600)
	os.WriteFile(filepath.Join(data, "a.txt"), nil, 0o644)
	return wasm, data
}

// A stand-in for the server's POST /v1/bots: it reads the three parts,
// recomputes the fingerprint from them as the server does, and answers
// status (201 with the entry when status is 0).
func publishServer(t *testing.T, status int, body string) (*Client, *[]string) {
	t.Helper()
	var said []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/bots" {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		mr, err := r.MultipartReader()
		if err != nil {
			t.Error(err)
			return
		}
		var meta Meta
		var wasm, data []byte
		var order []string
		for {
			p, err := mr.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil { // a body cut short, as when the client fails mid-send
				w.WriteHeader(400)
				return
			}
			b, _ := io.ReadAll(p)
			order = append(order, p.FormName())
			switch p.FormName() {
			case "meta":
				json.Unmarshal(b, &meta)
			case "wasm":
				wasm = b
			case "data.tar":
				data = b
			}
		}
		sum := sha256.Sum256(wasm)
		fp, err := fingerprint.Tar(hex.EncodeToString(sum[:]), int64(len(wasm)), bytes.NewReader(data))
		said = append(said, strings.Join(order, ","), meta.Name+"/"+meta.Version)
		if err != nil || fp.Hex != meta.Fingerprint {
			w.WriteHeader(400)
			io.WriteString(w, `{"error":"fingerprint mismatch"}`)
			return
		}
		if status == 0 {
			w.WriteHeader(201)
			json.NewEncoder(w).Encode(Entry{Fingerprint: fp.Hex, Name: meta.Name, Version: meta.Version, Coach: "Ada",
				PublishedAt: time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC), WasmBytes: fp.WasmBytes, DataBytes: fp.DataBytes})
			return
		}
		w.WriteHeader(status)
		io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return c, &said
}

func TestAPublishIsFiledAndTheServerFindsItsFingerprint(t *testing.T) {
	wasm, data := publishBot(t)
	for _, dataDir := range []string{data, ""} {
		p, err := fingerprint.Dir(wasm, dataDir)
		if err != nil {
			t.Fatal(err)
		}
		c, said := publishServer(t, 0, "")
		meta := Meta{Name: "mybot", Version: "1.0.0", Fingerprint: p.Hex}
		e, err := c.Publish(context.Background(), meta, wasm, dataDir)
		if err != nil {
			t.Fatalf("data %q: %v", dataDir, err)
		}
		if e.Fingerprint != p.Hex || e.DataBytes != p.DataBytes || e.Name != "mybot" {
			t.Fatalf("%+v", e)
		}
		if strings.Join(*said, " ") != "meta,wasm,data.tar mybot/1.0.0" {
			t.Fatalf("sent %v", *said)
		}
	}
}

func TestAPublishRefused(t *testing.T) {
	wasm, data := publishBot(t)
	p, _ := fingerprint.Dir(wasm, data)
	meta := Meta{Name: "again", Fingerprint: p.Hex}
	existing := `{"fingerprint":"` + p.Hex + `","name":"first","version":"0.1.0","coach":"Bea","shared_at":"2026-12-18T00:00:00Z"}`

	c, _ := publishServer(t, 409, `{"error":"this bot is published already","existing":`+existing+`}`)
	_, err := c.Publish(context.Background(), meta, wasm, data)
	var published *PublishedError
	if !errors.As(err, &published) || published.Existing.Name != "first" || published.Existing.Coach != "Bea" || published.Err.Status != 409 {
		t.Fatalf("409: %v", err)
	}
	var refused *Error
	if !errors.As(err, &refused) {
		t.Fatalf("a PublishedError is also the server's *Error: %v", err)
	}

	c, _ = publishServer(t, 409, `{"error":"published already"}`)
	if _, err := c.Publish(context.Background(), meta, wasm, data); !errors.As(err, &published) || published.Existing.Fingerprint != p.Hex {
		t.Fatalf("409 without the entry: %v", err)
	}

	c, _ = publishServer(t, 413, `{"error":"the data is over 1 GiB"}`)
	if _, err := c.Publish(context.Background(), meta, wasm, data); !errors.As(err, &refused) || refused.Status != 413 || refused.Message != "the data is over 1 GiB" || errors.As(err, &published) {
		t.Fatalf("413: %v", err)
	}

	c, _ = publishServer(t, 201, `{"fingerprint":"`+strings.Repeat("1", 64)+`","name":"other"}`)
	if _, err := c.Publish(context.Background(), meta, wasm, data); !errors.Is(err, ErrBadReceipt) || !strings.Contains(err.Error(), "not "+p.Hex) {
		t.Fatalf("filed under another fingerprint: %v", err)
	}

	c, _ = publishServer(t, 201, `not json`)
	if _, err := c.Publish(context.Background(), meta, wasm, data); !errors.Is(err, ErrBadReceipt) {
		t.Fatalf("201 that isn't JSON: %v", err)
	}

	meta.Fingerprint = strings.Repeat("0", 64)
	c, _ = publishServer(t, 0, "")
	if _, err := c.Publish(context.Background(), meta, wasm, data); !errors.As(err, &refused) || refused.Status != 400 {
		t.Fatalf("a wrong fingerprint: %v", err)
	}
}

// A file that can't be read is the publish's own failure, not the network's.
func TestALocalFailureIsNotTheNetworks(t *testing.T) {
	wasm, data := publishBot(t)
	p, _ := fingerprint.Dir(wasm, data)
	c, _ := publishServer(t, 0, "")
	if _, err := c.Publish(context.Background(), Meta{}, filepath.Join(data, "nothing.wasm"), ""); err == nil || errors.Is(err, ErrUnreachable) {
		t.Fatalf("no wasm: %v", err)
	}
	testfs.Unreadable(t, filepath.Join(data, "deep", "er", "w.bin"))
	_, err := c.Publish(context.Background(), Meta{Fingerprint: p.Hex}, wasm, data)
	var refused *Error
	if err == nil || errors.Is(err, ErrUnreachable) || errors.As(err, &refused) || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("%v", err)
	}
}

// noServer is an address no server answers at: no connection can be made
// to port 0. A server closed by its test frees its port for another
// test's server to take, which then answers in its place.
const noServer = "http://127.0.0.1:0"

func TestPublishWithNoServer(t *testing.T) {
	wasm, _ := publishBot(t)
	c, _ := New(noServer)
	if _, err := c.Publish(context.Background(), Meta{}, wasm, ""); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("%v", err)
	}
}

// cutServer reads the whole upload, then loses the answer as how says:
// "before" closes the connection with no answer; "mid" sends 201 and part
// of an entry, then closes; "early" closes before reading the upload.
func cutServer(t *testing.T, how string) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if how != "early" {
			io.Copy(io.Discard, r.Body)
		}
		if how == "mid" {
			w.Header().Set("Content-Length", "200")
			w.WriteHeader(201)
			io.WriteString(w, `{"fingerprint":"ab`)
			w.(http.Flusher).Flush()
		}
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		conn.Close()
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// A connection that breaks once the whole bot was sent, before the answer
// or within it, may have lost the answer to a bot filed: ErrAnswerLost,
// with ErrUnreachable. One that breaks before the bot was all sent, or a
// server not reached, is ErrUnreachable alone: the bot was not filed.
func TestALostAnswerIsToldFromAServerNotReached(t *testing.T) {
	wasm, _ := publishBot(t)
	big := filepath.Join(t.TempDir(), "big.wasm") // past what the connection buffers before the server reads
	os.WriteFile(big, append([]byte("\x00asm"), make([]byte, 32<<20)...), 0o644)
	for _, c := range []struct {
		how, wasm string
		lost      bool
	}{{"before", wasm, true}, {"mid", wasm, true}, {"early", big, false}} {
		p, err := fingerprint.Dir(c.wasm, "")
		if err != nil {
			t.Fatal(err)
		}
		_, err = cutServer(t, c.how).Publish(context.Background(), Meta{Fingerprint: p.Hex, Name: "x", Version: "1"}, c.wasm, "")
		if !errors.Is(err, ErrUnreachable) || errors.Is(err, ErrAnswerLost) != c.lost || errors.Is(err, ErrBadReceipt) {
			t.Errorf("%s: %v", c.how, err)
		}
	}
	c, _ := New(noServer)
	if _, err := c.Publish(context.Background(), Meta{}, wasm, ""); !errors.Is(err, ErrUnreachable) || errors.Is(err, ErrAnswerLost) {
		t.Fatalf("no server: %v", err)
	}
}

// The same folder always makes the same tar, whatever its files' times.
func TestTheDataTarIsTheSameEachTime(t *testing.T) {
	_, data := publishBot(t)
	var a, b bytes.Buffer
	if err := WriteDataTar(&a, data); err != nil {
		t.Fatal(err)
	}
	os.Chtimes(filepath.Join(data, "a.txt"), time.Now(), time.Now().Add(time.Hour))
	WriteDataTar(&b, data)
	if !bytes.Equal(a.Bytes(), b.Bytes()) {
		t.Fatal("two tars of one folder differ")
	}
	testfs.Symlink(t, "/etc/passwd", filepath.Join(data, "link"))
	if err := WriteDataTar(io.Discard, data); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("a symlink: %v", err)
	}
}

// A bot that wasn't measured sends no peak at all: a server older than the
// field refuses a publish that names it.
func TestMetaWithoutAPeakDoesNotNameIt(t *testing.T) {
	for peak, want := range map[int64]string{0: `{"name":"a","version":"1","fingerprint":"f"}`, 65536: `{"name":"a","version":"1","fingerprint":"f","memory_peak":65536}`} {
		if got, err := json.Marshal(Meta{Name: "a", Version: "1", Fingerprint: "f", MemoryPeak: peak}); err != nil || string(got) != want {
			t.Errorf("%s, %v", got, err)
		}
	}
}
