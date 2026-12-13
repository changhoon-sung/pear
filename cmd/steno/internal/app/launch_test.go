package app

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/jwulff/steno/internal/daemon"
)

func TestExplicitLaunchStartsCaptureOnlyOnce(t *testing.T) {
	for _, initial := range []string{"paused", "idle", "recording"} {
		t.Run(initial, func(t *testing.T) {
			path := fmt.Sprintf("/tmp/pear-launch-%d.sock", time.Now().UnixNano())
			listener, err := net.Listen("unix", path)
			if err != nil {
				t.Fatal(err)
			}
			defer os.Remove(path)
			defer listener.Close()
			calls := make(chan []string, 1)
			go func() {
				conn, err := listener.Accept()
				if err != nil {
					return
				}
				defer conn.Close()
				conn.SetDeadline(time.Now().Add(3 * time.Second))
				var got []string
				defer func() { calls <- got }()
				scan, send := json.NewDecoder(conn), json.NewEncoder(conn)
				state := initial
				for {
					var cmd daemon.Command
					if scan.Decode(&cmd) != nil {
						return
					}
					got = append(got, cmd.Cmd)
					switch cmd.Cmd {
					case "start", "resume":
						if cmd.Cmd == "start" && (cmd.SystemAudio == nil || !*cmd.SystemAudio || cmd.Locale != "ko-KR" || cmd.Device != "test") {
							got = append(got, "settings lost")
						}
						state = "recording"
						send.Encode(daemon.Response{OK: true, Recording: daemon.BoolPtr(true)})
					case "status":
						send.Encode(daemon.Response{OK: true, Status: state, Recording: daemon.BoolPtr(state == "recording"), Paused: daemon.BoolPtr(state == "paused"), SystemAudio: daemon.BoolPtr(true), Locale: "ko-KR", Device: "test"})
						if state == "recording" {
							state = "paused"
						}
					default:
						return
					}
				}
			}()
			client, err := daemon.Connect(path)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			m := New()
			m.client, m.connected = client, true
			first := m.attachStatusCmd()
			m, _ = applyUpdate(m, first())
			if !m.recording || m.engineStatus != StatusRecording || !m.systemAudio || m.locale != "ko-KR" {
				t.Fatal("missing confirmed capture state after launch")
			}
			// The server was paused after the initial status reply. A
			// subsequent attach inside this TUI must leave it paused.
			again := m.attachStatusCmd()
			m, _ = applyUpdate(m, again())
			if m.engineStatus != StatusPaused || m.recording {
				t.Fatal("reconnect resumed an in-app pause")
			}
			client.Close()
			want := []string{"status", "status"}
			if initial == "paused" {
				want = []string{"status", "resume", "status", "status"}
			}
			if initial == "idle" {
				want = []string{"status", "start", "status", "status"}
			}
			if got := <-calls; !reflect.DeepEqual(got, want) {
				t.Fatalf("commands %v, want %v", got, want)
			}
		})
	}
}
