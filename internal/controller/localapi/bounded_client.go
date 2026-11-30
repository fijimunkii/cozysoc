package localapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"time"
	"unicode/utf8"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
)

// ErrBoundedResponse reports a response that is not exactly one well-formed
// frame within the caller's size limit.
var ErrBoundedResponse = errors.New("controller response is not one bounded frame")

// ErrInexactObject reports JSON that is not one object with exactly the
// expected keys.
var ErrInexactObject = errors.New("JSON object does not have exactly the expected keys")

const boundedRequestID = "cli"

// CallBounded makes a parameterless call for a caller that treats the answer
// as untrusted input and must bound it before any of it is decoded.
//
// Call decodes the response as it streams from the socket and has no size
// limit of its own, and encoding/json matches the envelope's keys without
// regard to case and lets a repeated key replace an earlier value. CallBounded
// instead reads at most maxFrameBytes+1 bytes from the socket, up to the
// controller closing the connection, and fails with ErrBoundedResponse if
// there is more, if anything follows the one JSON object, or if the envelope
// is not exact: only the keys version, id, result and error, each at most
// once and none null, either a result or an error but not both, and the id
// this call sent (an error may instead carry the empty id the controller sends
// when it failed before reading one). The controller closes the connection
// after its answer, so a peer that keeps it open fails the call when the
// request deadline passes.
func (c *Client) CallBounded(ctx context.Context, method string, maxFrameBytes int) (json.RawMessage, error) {
	if maxFrameBytes <= 0 {
		return nil, ErrBoundedResponse
	}
	secret, err := loadSessionSecret(c.stateDir)
	if err != nil {
		return nil, err
	}
	dialer := net.Dialer{Timeout: requestTimeout}
	conn, err := dialer.DialContext(ctx, "unix", c.socket)
	if err != nil {
		return nil, fmt.Errorf("connect to controller: %w", err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	_ = conn.SetDeadline(time.Now().Add(requestTimeout))

	request := api.Request{Version: api.Version, ID: boundedRequestID, Method: method, Auth: secret}
	if err := json.NewEncoder(conn).Encode(request); err != nil {
		return nil, fmt.Errorf("send controller request: %w", err)
	}
	frame, err := io.ReadAll(io.LimitReader(conn, int64(maxFrameBytes)+1))
	if err != nil {
		return nil, fmt.Errorf("read controller response: %w", err)
	}
	if len(frame) > maxFrameBytes {
		return nil, ErrBoundedResponse
	}
	return decodeBoundedResponse(frame)
}

func decodeBoundedResponse(frame []byte) (json.RawMessage, error) {
	envelope, err := ExactObject(frame, []string{"version", "id"}, []string{"result", "error"})
	if err != nil {
		return nil, ErrBoundedResponse
	}
	var version int
	var id string
	if json.Unmarshal(envelope["version"], &version) != nil || json.Unmarshal(envelope["id"], &id) != nil {
		return nil, ErrBoundedResponse
	}
	if version != api.Version {
		return nil, fmt.Errorf("controller API version mismatch: got %d want %d", version, api.Version)
	}
	result, hasResult := envelope["result"]
	failure, hasError := envelope["error"]
	if hasResult == hasError {
		return nil, ErrBoundedResponse
	}
	if hasError {
		// An error carries this call's id, or the empty id the controller sends
		// when it failed before it had read one. Any other id is not an answer
		// to this call.
		if id != boundedRequestID && id != "" {
			return nil, ErrBoundedResponse
		}
		fields, err := ExactObject(failure, []string{"code", "message"}, nil)
		var code, message string
		if err != nil || json.Unmarshal(fields["code"], &code) != nil || json.Unmarshal(fields["message"], &message) != nil {
			return nil, ErrBoundedResponse
		}
		return nil, &ResponseError{Code: code, Message: message}
	}
	if id != boundedRequestID {
		return nil, ErrBoundedResponse
	}
	return result, nil
}

// ExactObject reads raw as one JSON object whose keys must be exactly the given
// names, compared byte for byte. It rejects an unknown key (including one that
// differs only by case), a repeated key, a null value, a missing required key,
// invalid UTF-8 and anything other than white space after the object. Values
// are returned undecoded. The caller bounds the size of raw.
func ExactObject(raw []byte, required, optional []string) (map[string]json.RawMessage, error) {
	if len(raw) == 0 || !utf8.Valid(raw) {
		return nil, ErrInexactObject
	}
	allowed := make(map[string]bool, len(required)+len(optional))
	for _, name := range required {
		allowed[name] = true
	}
	for _, name := range optional {
		allowed[name] = true
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return nil, ErrInexactObject
	}
	fields := make(map[string]json.RawMessage, len(allowed))
	for decoder.More() {
		token, err := decoder.Token()
		name, ok := token.(string)
		if err != nil || !ok || !allowed[name] {
			return nil, ErrInexactObject
		}
		if _, repeated := fields[name]; repeated {
			return nil, ErrInexactObject
		}
		var value json.RawMessage
		if decoder.Decode(&value) != nil || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return nil, ErrInexactObject
		}
		fields[name] = value
	}
	if token, err := decoder.Token(); err != nil || token != json.Delim('}') {
		return nil, ErrInexactObject
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, ErrInexactObject
	}
	for _, name := range required {
		if _, ok := fields[name]; !ok {
			return nil, ErrInexactObject
		}
	}
	return fields, nil
}
