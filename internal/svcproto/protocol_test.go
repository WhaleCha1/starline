package svcproto

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
)

type countingReader struct {
	r     io.Reader
	reads int
}

func (c *countingReader) Read(p []byte) (int, error) {
	c.reads++
	return c.r.Read(p)
}

func TestReadFrameBufferedLargeRoundTrip(t *testing.T) {
	yamlPayload := []byte(strings.Repeat("proxies:\n  - name: node\n    type: ss\n", 18000))
	if len(yamlPayload) < 512*1024 {
		t.Fatalf("expected payload >= 512 KiB, got %d", len(yamlPayload))
	}
	paramsRaw, err := json.Marshal(ReloadParams{YAML: yamlPayload})
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	req := Request{
		ID:     "large-1",
		Method: MethodReload,
		Params: paramsRaw,
	}

	var wire bytes.Buffer
	if err := WriteFrame(&wire, req); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}
	if wire.Len() < 512*1024 {
		t.Fatalf("expected wire frame >= 512 KiB, got %d", wire.Len())
	}

	// Via ReadFrameBuffered.
	cr1 := &countingReader{r: bytes.NewReader(wire.Bytes())}
	br1 := bufio.NewReaderSize(cr1, FrameReadBufferSize)
	line1, err := ReadFrameBuffered(br1, MaxFrameBytes)
	if err != nil {
		t.Fatalf("ReadFrameBuffered: %v", err)
	}
	if cr1.reads >= 20 {
		t.Fatalf("expected < 20 Read calls for %d-byte frame, got %d", wire.Len(), cr1.reads)
	}
	var got1 Request
	if err := json.Unmarshal(line1, &got1); err != nil {
		t.Fatalf("unmarshal got1: %v", err)
	}
	var gotParams1 ReloadParams
	if err := json.Unmarshal(got1.Params, &gotParams1); err != nil {
		t.Fatalf("unmarshal gotParams1: %v", err)
	}
	if !bytes.Equal(gotParams1.YAML, yamlPayload) {
		t.Fatalf("YAML mismatch after ReadFrameBuffered round-trip (len %d vs %d)", len(gotParams1.YAML), len(yamlPayload))
	}

	// Via ReadFrame passing *bufio.Reader.
	cr2 := &countingReader{r: bytes.NewReader(wire.Bytes())}
	br2 := bufio.NewReaderSize(cr2, FrameReadBufferSize)
	line2, err := ReadFrame(br2, MaxFrameBytes)
	if err != nil {
		t.Fatalf("ReadFrame(*bufio.Reader): %v", err)
	}
	if cr2.reads >= 20 {
		t.Fatalf("expected < 20 Read calls via ReadFrame(*bufio.Reader), got %d", cr2.reads)
	}
	if !bytes.Equal(line1, line2) {
		t.Fatal("ReadFrame(*bufio.Reader) output differs from ReadFrameBuffered")
	}
}

func TestReadFrameBufferedConsecutiveFramesAndNoAliasing(t *testing.T) {
	// Include a frame whose \r\n splits cleanly across the 64 KiB buffer boundary.
	boundaryPayload := strings.Repeat("b", FrameReadBufferSize-1)
	frames := []string{
		`{"id":"1","method":"status"}`,
		``,
		boundaryPayload,
		`{"id":"4","method":"stop"}`,
	}

	var wire bytes.Buffer
	wire.WriteString(frames[0] + "\r\n")
	wire.WriteString(frames[1] + "\n")
	wire.WriteString(frames[2] + "\r\n")
	wire.WriteString(frames[3] + "\n")

	cr := &countingReader{r: bytes.NewReader(wire.Bytes())}
	br := bufio.NewReaderSize(cr, FrameReadBufferSize)

	results := make([][]byte, 0, len(frames))
	for i := range frames {
		got, err := ReadFrameBuffered(br, MaxFrameBytes)
		if err != nil {
			t.Fatalf("frame %d ReadFrameBuffered: %v", i, err)
		}
		results = append(results, got)
	}

	// Verify earlier slices were not aliased/overwritten by subsequent reads.
	for i, want := range frames {
		if string(results[i]) != want {
			t.Fatalf("frame %d mismatch: len got=%d want=%d", i, len(results[i]), len(want))
		}
	}

	if _, err := ReadFrameBuffered(br, MaxFrameBytes); !errors.Is(err, io.EOF) {
		t.Fatalf("expected io.EOF after last frame, got %v", err)
	}
}

func TestReadFrameBufferedEOFWithoutNewline(t *testing.T) {
	br := bufio.NewReaderSize(strings.NewReader(`{"id":"eof-1","method":"status"}`+"\r"), FrameReadBufferSize)
	got, err := ReadFrameBuffered(br, 1024)
	if err != nil {
		t.Fatalf("ReadFrameBuffered EOF frame: %v", err)
	}
	if string(got) != `{"id":"eof-1","method":"status"}` {
		t.Fatalf("unexpected EOF frame: %q", string(got))
	}
	if _, err := ReadFrameBuffered(br, 1024); !errors.Is(err, io.EOF) {
		t.Fatalf("expected io.EOF on second read, got %v", err)
	}
}

func TestReadFrameBufferedExactMaxAndOverflow(t *testing.T) {
	const limit = 128

	// Exact limit payload + newline succeeds.
	exact := strings.Repeat("x", limit) + "\n"
	got, err := ReadFrameBuffered(bufio.NewReaderSize(strings.NewReader(exact), FrameReadBufferSize), limit)
	if err != nil {
		t.Fatalf("exact limit frame failed: %v", err)
	}
	if len(got) != limit {
		t.Fatalf("expected len=%d, got %d", limit, len(got))
	}

	// limit + 1 with newline fails closed.
	overWithNL := strings.Repeat("x", limit+1) + "\n"
	if _, err := ReadFrameBuffered(bufio.NewReaderSize(strings.NewReader(overWithNL), FrameReadBufferSize), limit); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("expected ErrFrameTooLarge for limit+1 with newline, got %v", err)
	}

	// limit + 1 without newline fails closed.
	overNoNL := strings.Repeat("x", limit+1)
	if _, err := ReadFrameBuffered(bufio.NewReaderSize(strings.NewReader(overNoNL), FrameReadBufferSize), limit); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("expected ErrFrameTooLarge for limit+1 without newline, got %v", err)
	}

	// Multi-chunk overflow across 64 KiB boundary fails closed.
	const multiLimit = FrameReadBufferSize + 1024
	multiOver := strings.Repeat("y", multiLimit+1) + "\n"
	if _, err := ReadFrameBuffered(bufio.NewReaderSize(strings.NewReader(multiOver), FrameReadBufferSize), multiLimit); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("expected ErrFrameTooLarge for multi-chunk overflow, got %v", err)
	}

	// Exact MaxFrameBytes payload succeeds; MaxFrameBytes+1 rejects.
	maxExact := make([]byte, MaxFrameBytes+1)
	for i := 0; i < MaxFrameBytes; i++ {
		maxExact[i] = 'a'
	}
	maxExact[MaxFrameBytes] = '\n'
	gotMax, err := ReadFrameBuffered(bufio.NewReaderSize(bytes.NewReader(maxExact), FrameReadBufferSize), MaxFrameBytes)
	if err != nil {
		t.Fatalf("exact MaxFrameBytes failed: %v", err)
	}
	if len(gotMax) != MaxFrameBytes {
		t.Fatalf("expected len=%d, got %d", MaxFrameBytes, len(gotMax))
	}

	maxOver := make([]byte, MaxFrameBytes+1)
	for i := range maxOver {
		maxOver[i] = 'a'
	}
	if _, err := ReadFrameBuffered(bufio.NewReaderSize(bytes.NewReader(maxOver), FrameReadBufferSize), MaxFrameBytes); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("expected ErrFrameTooLarge for MaxFrameBytes+1, got %v", err)
	}
}

func TestReadFrameUnbufferedPreservesConsecutiveFrames(t *testing.T) {
	// countingReader does not implement io.ByteReader, forcing the unbuffered fallback path.
	raw := &countingReader{r: strings.NewReader("first\nsecond\r\n")}
	got1, err := ReadFrame(raw, 64)
	if err != nil {
		t.Fatalf("first ReadFrame: %v", err)
	}
	got2, err := ReadFrame(raw, 64)
	if err != nil {
		t.Fatalf("second ReadFrame: %v", err)
	}
	if string(got1) != "first" || string(got2) != "second" {
		t.Fatalf("unexpected frames: %q, %q", string(got1), string(got2))
	}
}

func TestStatusResultHandshakeFieldsAndOmitEmpty(t *testing.T) {
	if DefaultControllerPort != 9097 {
		t.Fatalf("expected DefaultControllerPort=9097, got %d", DefaultControllerPort)
	}
	if ProtocolVersion < 1 {
		t.Fatalf("expected ProtocolVersion>=1, got %d", ProtocolVersion)
	}

	legacyJSON, err := json.Marshal(StatusResult{Running: false, State: "stopped"})
	if err != nil {
		t.Fatalf("marshal legacy StatusResult: %v", err)
	}
	if strings.Contains(string(legacyJSON), "protocol_version") || strings.Contains(string(legacyJSON), "capabilities") {
		t.Fatalf("expected empty handshake fields omitted, got %s", string(legacyJSON))
	}

	fullJSON, err := json.Marshal(StatusResult{
		Running:         true,
		State:           "running",
		ProtocolVersion: ProtocolVersion,
		Capabilities:    AllowedMethods(),
	})
	if err != nil {
		t.Fatalf("marshal full StatusResult: %v", err)
	}
	var decoded StatusResult
	if err := json.Unmarshal(fullJSON, &decoded); err != nil {
		t.Fatalf("unmarshal full StatusResult: %v", err)
	}
	if decoded.ProtocolVersion != ProtocolVersion {
		t.Fatalf("expected ProtocolVersion=%d, got %d", ProtocolVersion, decoded.ProtocolVersion)
	}
	wantCaps := AllowedMethods()
	if len(decoded.Capabilities) != len(wantCaps) {
		t.Fatalf("expected %d capabilities, got %v", len(wantCaps), decoded.Capabilities)
	}
	for i := range wantCaps {
		if decoded.Capabilities[i] != wantCaps[i] {
			t.Fatalf("capability[%d]: want %q got %q", i, wantCaps[i], decoded.Capabilities[i])
		}
	}
}

func BenchmarkReadFrameBuffered512K(b *testing.B) {
	payload := append(bytes.Repeat([]byte("a"), 512*1024), '\n')
	src := bytes.NewReader(payload)
	br := bufio.NewReaderSize(src, FrameReadBufferSize)

	b.SetBytes(int64(len(payload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		src.Reset(payload)
		br.Reset(src)
		if _, err := ReadFrameBuffered(br, MaxFrameBytes); err != nil {
			b.Fatalf("ReadFrameBuffered: %v", err)
		}
	}
}
