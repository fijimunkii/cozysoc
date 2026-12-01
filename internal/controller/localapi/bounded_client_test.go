package localapi

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
)

type fakePeerWrite struct {
	written int
	err     error
}

// startFakePeer listens on a real Unix socket in a state directory with a
// valid session secret, reads one request and writes the given bytes. It
// reports how much of them the client let it write.
func startFakePeer(t *testing.T, response []byte, closeAfter bool) (stateDir string, writes <-chan fakePeerWrite) {
	t.Helper()
	dir, err := os.MkdirTemp("", "cz-bounded-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if _, err := createSessionSecret(dir); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", filepath.Join(dir, SocketFilename))
	if err != nil {
		t.Fatal(err)
	}
	hold := make(chan struct{})
	t.Cleanup(func() { close(hold); _ = listener.Close() })
	results := make(chan fakePeerWrite, 4)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
				if _, err := bufio.NewReader(conn).ReadBytes('\n'); err != nil {
					results <- fakePeerWrite{err: err}
					return
				}
				n, err := conn.Write(response)
				results <- fakePeerWrite{written: n, err: err}
				if !closeAfter {
					<-hold
				}
			}()
		}
	}()
	return dir, results
}

const boundedTestLimit = 4096

func TestCallBoundedReadsARealHealthAnswer(t *testing.T) {
	server := startMutationTestServer(t, &mutationTestHandler{})
	client := NewClient(server.stateDir)
	bounded, err := client.CallBounded(context.Background(), api.MethodHealth, boundedTestLimit)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := client.Call(context.Background(), api.MethodHealth)
	if err != nil || !bytes.Equal(bytes.TrimSpace(bounded), bytes.TrimSpace(plain)) || !strings.Contains(string(bounded), `"gap_count":0`) {
		t.Fatalf("bounded=%s plain=%s err=%v", bounded, plain, err)
	}

	// A controller error keeps its typed code.
	_, err = client.CallBounded(context.Background(), "no.such.method", boundedTestLimit)
	var response *ResponseError
	if !errors.As(err, &response) || response.Code != "method_not_found" {
		t.Fatalf("unknown method error = %v", err)
	}
	// A real answer that does not fit the caller's limit is refused whole.
	if _, err := client.CallBounded(context.Background(), api.MethodHealth, 16); !errors.Is(err, ErrBoundedResponse) {
		t.Fatalf("answer over a 16-byte limit: %v", err)
	}
	if _, err := client.CallBounded(context.Background(), api.MethodHealth, 0); !errors.Is(err, ErrBoundedResponse) {
		t.Fatalf("zero limit: %v", err)
	}
}

func TestCallBoundedLimitsTheFrameBeforeDecoding(t *testing.T) {
	const result = `{"state":"ok","gap_count":0}`
	const head = `{"version":1,"id":"cli","result":` + result
	pad := func(total int) string {
		return head + strings.Repeat(" ", total-len(head)-2) + "}\n"
	}
	if len(pad(boundedTestLimit)) != boundedTestLimit {
		t.Fatal("fixture is not at the limit")
	}

	// At the limit the frame is read; one byte more is refused although its
	// result is small and valid.
	dir, _ := startFakePeer(t, []byte(pad(boundedTestLimit)), true)
	if got, err := NewClient(dir).CallBounded(context.Background(), api.MethodHealth, boundedTestLimit); err != nil || string(got) != result {
		t.Fatalf("frame at the limit: %s %v", got, err)
	}
	over := []byte(pad(boundedTestLimit + 1))
	dir, _ = startFakePeer(t, over, true)
	if got, err := NewClient(dir).CallBounded(context.Background(), api.MethodHealth, boundedTestLimit); !errors.Is(err, ErrBoundedResponse) {
		t.Fatalf("frame one byte over the limit: %s %v", got, err)
	}
	// The unbounded call accepts the same bytes, which is why this route does
	// not use it.
	if got, err := NewClient(dir).Call(context.Background(), api.MethodHealth); err != nil || string(got) != result {
		t.Fatalf("unbounded call: %s %v", got, err)
	}

	// A peer that streams far more than the limit is cut off: the client stops
	// reading after one byte past the limit and closes the connection, so the
	// peer cannot finish writing.
	const streamed = 8 << 20
	dir, writes := startFakePeer(t, []byte(head+strings.Repeat(" ", streamed)), true)
	started := time.Now()
	if got, err := NewClient(dir).CallBounded(context.Background(), api.MethodHealth, boundedTestLimit); !errors.Is(err, ErrBoundedResponse) {
		t.Fatalf("streamed response: %d bytes %v", len(got), err)
	}
	if elapsed := time.Since(started); elapsed > requestTimeout {
		t.Fatalf("an oversized stream was read for %s", elapsed)
	}
	select {
	case write := <-writes:
		if write.err == nil || write.written >= streamed {
			t.Fatalf("the peer wrote %d of %d bytes, err=%v", write.written, streamed, write.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the peer was still writing after the call returned")
	}
}

func TestCallBoundedRequiresAnExactEnvelope(t *testing.T) {
	const result = `{"state":"ok","gap_count":0}`
	for name, frame := range map[string]string{
		"trailing value":           `{"version":1,"id":"cli","result":` + result + `}` + "\n" + `{"version":1,"id":"cli","result":{}}` + "\n",
		"trailing text":            `{"version":1,"id":"cli","result":` + result + `} x`,
		"repeated result":          `{"version":1,"id":"cli","result":{"state":"ok","gap_count":3},"result":` + result + `}`,
		"repeated version":         `{"version":2,"version":1,"id":"cli","result":` + result + `}`,
		"case-variant result":      `{"version":1,"id":"cli","RESULT":` + result + `}`,
		"case variant beside it":   `{"version":1,"id":"cli","result":` + result + `,"Result":{"state":"ok","gap_count":3}}`,
		"case-variant version":     `{"Version":1,"id":"cli","result":` + result + `}`,
		"unknown key":              `{"version":1,"id":"cli","result":` + result + `,"extra":1}`,
		"result and error":         `{"version":1,"id":"cli","result":` + result + `,"error":{"code":"internal_error","message":"m"}}`,
		"neither result nor error": `{"version":1,"id":"cli"}`,
		"null result":              `{"version":1,"id":"cli","result":null}`,
		"missing version":          `{"id":"cli","result":` + result + `}`,
		"missing id":               `{"version":1,"result":` + result + `}`,
		"another call's id":        `{"version":1,"id":"other","result":` + result + `}`,
		"text version":             `{"version":"1","id":"cli","result":` + result + `}`,
		"error with an extra key":  `{"version":1,"id":"cli","error":{"code":"c","message":"m","Code":"d"}}`,
		"error without a message":  `{"version":1,"id":"cli","error":{"code":"c"}}`,
		"list":                     `[{"version":1,"id":"cli","result":` + result + `}]`,
		"invalid UTF-8":            "{\"version\":1,\"id\":\"cli\",\"result\":{\"state\":\"ok\xff\",\"gap_count\":0}}",
		"truncated":                `{"version":1,"id":"cli","result":{"state":"ok"`,
		"empty":                    ``,
	} {
		t.Run(name, func(t *testing.T) {
			dir, _ := startFakePeer(t, []byte(frame), true)
			if got, err := NewClient(dir).CallBounded(context.Background(), api.MethodHealth, boundedTestLimit); !errors.Is(err, ErrBoundedResponse) {
				t.Fatalf("accepted %q as %s (err=%v)", frame, got, err)
			}
		})
	}

	// An error answer carries this call's id, or the empty id the controller
	// sends when it failed before reading one. Another call's id is refused.
	for _, id := range []string{"cli", ""} {
		dir, _ := startFakePeer(t, []byte(`{"version":1,"id":"`+id+`","error":{"code":"unauthorized","message":"authentication failed"}}`+"\n"), true)
		_, err := NewClient(dir).CallBounded(context.Background(), api.MethodHealth, boundedTestLimit)
		var response *ResponseError
		if !errors.As(err, &response) || response.Code != "unauthorized" || response.Message != "authentication failed" {
			t.Fatalf("error envelope with id %q: %v", id, err)
		}
	}
	dir, _ := startFakePeer(t, []byte(`{"version":1,"id":"other","error":{"code":"unauthorized","message":"authentication failed"}}`+"\n"), true)
	_, err := NewClient(dir).CallBounded(context.Background(), api.MethodHealth, boundedTestLimit)
	var foreign *ResponseError
	if !errors.Is(err, ErrBoundedResponse) || errors.As(err, &foreign) {
		t.Fatalf("error envelope with another call's id: %v", err)
	}
	dir, _ = startFakePeer(t, []byte(`{"version":2,"id":"cli","result":`+result+`}`), true)
	if _, err := NewClient(dir).CallBounded(context.Background(), api.MethodHealth, boundedTestLimit); err == nil || errors.Is(err, ErrBoundedResponse) || !strings.Contains(err.Error(), "version mismatch") {
		t.Fatalf("version mismatch: %v", err)
	}
}

// The frame ends when the controller closes the connection. A peer that sends
// a valid frame and keeps the connection open could send more, so the call
// does not return the frame; it fails when the caller's context ends.
func TestCallBoundedDoesNotAcceptAFrameFromAnOpenConnection(t *testing.T) {
	dir, _ := startFakePeer(t, []byte(`{"version":1,"id":"cli","result":{"state":"ok","gap_count":0}}`+"\n"), false)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	started := time.Now()
	got, err := NewClient(dir).CallBounded(ctx, api.MethodHealth, boundedTestLimit)
	if err == nil || got != nil {
		t.Fatalf("returned %s from a connection the peer kept open", got)
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("the call outlived its context by %s", elapsed)
	}
}

func TestExactObject(t *testing.T) {
	fields, err := ExactObject([]byte(` {"a":1,"b":"x"} `+"\n"), []string{"a"}, []string{"b", "c"})
	if err != nil || string(fields["a"]) != "1" || string(fields["b"]) != `"x"` || len(fields) != 2 {
		t.Fatalf("%v %v", fields, err)
	}
	for name, raw := range map[string]string{
		"missing required": `{"b":"x"}`,
		"unknown":          `{"a":1,"d":2}`,
		"case variant":     `{"A":1}`,
		"repeated":         `{"a":1,"a":1}`,
		"null":             `{"a":null}`,
		"trailing":         `{"a":1}{}`,
		"not an object":    `1`,
		"empty":            ``,
	} {
		if fields, err := ExactObject([]byte(raw), []string{"a"}, []string{"b", "c"}); !errors.Is(err, ErrInexactObject) {
			t.Fatalf("%s: accepted %s as %v", name, raw, fields)
		}
	}
}
