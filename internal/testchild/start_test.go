package testchild

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// server is set to the port in a process of this binary that is Start's server.
// With prints set too, it prints that and exits.
const (
	server = "OBPL_TESTCHILD_PORT"
	prints = "OBPL_TESTCHILD_PRINTS"
)

func TestMain(m *testing.M) {
	port := os.Getenv(server)
	if port == "" {
		os.Exit(m.Run())
	}
	if text := os.Getenv(prints); text != "" {
		fmt.Print(text)
		os.Exit(1)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	fmt.Println("serving at http://127.0.0.1:" + port)
	http.Serve(ln, answer(fmt.Sprint(os.Getpid())))
}

func answer(text string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, text) })
}

// Another server takes the port before Start's own is up. Its answers are not
// taken for that server's: Start goes on to another port.
func TestStartWhenAnotherServerTakesThePort(t *testing.T) {
	t.Parallel()
	var cmd *exec.Cmd
	taken := 2 // ports
	url, stop, err := Start("serving at ", func(port int) *exec.Cmd {
		cmd = exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(), fmt.Sprintf("%s=%d", server, port))
		if taken > 0 {
			ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
			if err != nil { // somebody else was faster: this try fails, the next takes its port
				cmd.Env = append(cmd.Env, prints+"=no port to take")
				return cmd
			}
			taken--
			t.Cleanup(func() { ln.Close() })
			go http.Serve(ln, answer("a stranger"))
		}
		return cmd
	}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var pid int
	if fmt.Fscan(resp.Body, &pid); pid != cmd.Process.Pid || taken != 0 {
		t.Fatalf("%s is answered by process %d, want %d; %d ports not taken", url, pid, cmd.Process.Pid, taken)
	}
}

// A server that exits before it has printed the whole line is given up, with
// what it printed, though that holds its URL.
func TestStartGivesUp(t *testing.T) {
	t.Parallel()
	for name, text := range map[string]string{
		"no URL":                    "no port\n",
		"cut off within the line":   "serving at URL",
		"another line with its URL": "not yet at URL\n",
	} {
		tries, last := 0, ""
		_, stop, err := Start("serving at ", func(port int) *exec.Cmd {
			tries++
			last = strings.ReplaceAll(text, "URL", fmt.Sprintf("http://127.0.0.1:%d", port))
			cmd := exec.Command(os.Args[0])
			cmd.Env = append(os.Environ(), fmt.Sprintf("%s=%d", server, port), prints+"="+last)
			return cmd
		}, time.Minute)
		if err == nil {
			stop()
		}
		if err == nil || !strings.HasSuffix(err.Error(), ": "+strings.TrimSpace(last)) || tries != 5 {
			t.Errorf("%s: after %d tries: %v", name, tries, err)
		}
	}
}
