package resp

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

func encode(args ...string) string {
	var b bytes.Buffer
	w := bufio.NewWriter(&b)
	WriteCommand(w, args...)
	w.Flush()
	return b.String()
}

func TestReadRequestParsesCommands(t *testing.T) {
	cases := [][]string{
		{"PING"},
		{"GET", "product:42"},
		{"SET", "k", "a value with spaces"},
		{"SET", "k", ""},
		{"SET", "k", "line one\r\nline two"},
	}
	for _, args := range cases {
		r := NewReader(strings.NewReader(encode(args...)), 1024)
		got, err := r.ReadRequest()
		if err != nil {
			t.Fatalf("ReadRequest(%q): %v", args, err)
		}
		if strings.Join(got, "\x00") != strings.Join(args, "\x00") {
			t.Fatalf("got %q, want %q", got, args)
		}
	}
}

func TestReadRequestHandlesBytesArrivingOneAtATime(t *testing.T) {
	raw := encode("SET", "key", "value") + encode("GET", "key")
	r := NewReader(iotest.OneByteReader(strings.NewReader(raw)), 1024)
	first, err := r.ReadRequest()
	if err != nil || len(first) != 3 || first[2] != "value" {
		t.Fatalf("first request: %q, %v", first, err)
	}
	second, err := r.ReadRequest()
	if err != nil || len(second) != 2 || second[0] != "GET" {
		t.Fatalf("second request: %q, %v", second, err)
	}
	if _, err := r.ReadRequest(); !errors.Is(err, io.EOF) {
		t.Fatalf("expected EOF after the last request, got %v", err)
	}
}

func TestReadRequestRejectsInvalidInput(t *testing.T) {
	cases := map[string]string{
		"inline command":          "PING\r\n",
		"array without count":     "*\r\n",
		"array count not integer": "*x\r\n",
		"negative array count":    "*-1\r\n",
		"zero array count":        "*0\r\n",
		"too many arguments":      "*17\r\n",
		"array count too long":    "*1234567890\r\n",
		"element not bulk":        "*1\r\n+OK\r\n",
		"bulk length not integer": "*1\r\n$abc\r\n",
		"bulk length negative":    "*1\r\n$-1\r\n",
		"bulk length too long":    "*1\r\n$1234567890\r\n",
		"bulk missing crlf":       "*1\r\n$3\r\nabcXY",
		"bare newline":            "*1\n",
	}
	for name, raw := range cases {
		r := NewReader(strings.NewReader(raw), 1<<20)
		if _, err := r.ReadRequest(); !errors.Is(err, ErrProtocol) {
			t.Errorf("%s: got %v, want ErrProtocol", name, err)
		}
	}
}

func TestReadRequestRejectsOversizeBeforeReadingTheValue(t *testing.T) {
	r := NewReader(strings.NewReader("*2\r\n$3\r\nGET\r\n$999999999\r\n"), 1024)
	if _, err := r.ReadRequest(); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("got %v, want ErrTooLarge", err)
	}
}

func TestReadRequestLimitsTotalSize(t *testing.T) {
	raw := encode("SET", strings.Repeat("a", 600), strings.Repeat("b", 600))
	r := NewReader(strings.NewReader(raw), 1000)
	if _, err := r.ReadRequest(); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("got %v, want ErrTooLarge", err)
	}
}

func TestReadRequestRejectsOverlongLine(t *testing.T) {
	raw := "*1\r\n$" + strings.Repeat("1", 10000) + "\r\n"
	r := NewReader(strings.NewReader(raw), 1<<20)
	if _, err := r.ReadRequest(); !errors.Is(err, ErrProtocol) {
		t.Fatalf("got %v, want ErrProtocol", err)
	}
}

func TestReadRequestTruncatedInputIsNotAProtocolError(t *testing.T) {
	r := NewReader(strings.NewReader("*2\r\n$3\r\nGET\r\n$5\r\nab"), 1024)
	_, err := r.ReadRequest()
	if err == nil || errors.Is(err, ErrProtocol) {
		t.Fatalf("got %v, want an io error", err)
	}
}

func TestWaitDoesNotConsumeInput(t *testing.T) {
	r := NewReader(strings.NewReader(encode("PING")), 1024)
	if err := r.Wait(); err != nil {
		t.Fatal(err)
	}
	args, err := r.ReadRequest()
	if err != nil || len(args) != 1 || args[0] != "PING" {
		t.Fatalf("got %q, %v", args, err)
	}
}

func TestReadReplyKinds(t *testing.T) {
	raw := "+OK\r\n-ERR boom\r\n:42\r\n:-3\r\n$5\r\nhello\r\n$0\r\n\r\n$-1\r\n"
	br := bufio.NewReader(strings.NewReader(raw))
	want := []Reply{
		{Kind: '+', Str: "OK"},
		{Kind: '-', Str: "ERR boom"},
		{Kind: ':', Int: 42},
		{Kind: ':', Int: -3},
		{Kind: '$', Str: "hello"},
		{Kind: '$', Str: ""},
		{Kind: '$', Null: true},
	}
	for i, w := range want {
		got, err := ReadReply(br, 1024)
		if err != nil {
			t.Fatalf("reply %d: %v", i, err)
		}
		if got != w {
			t.Fatalf("reply %d: got %+v, want %+v", i, got, w)
		}
	}
}

func TestReadReplyRejectsBadInput(t *testing.T) {
	cases := map[string]string{
		"array reply":    "*1\r\n",
		"unknown type":   "?x\r\n",
		"bad integer":    ":abc\r\n",
		"bulk too large": "$2000\r\n",
		"empty line":     "\r\n",
	}
	for name, raw := range cases {
		_, err := ReadReply(bufio.NewReader(strings.NewReader(raw)), 1024)
		if err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestWritersProduceRESP(t *testing.T) {
	var b bytes.Buffer
	w := bufio.NewWriter(&b)
	WriteSimple(w, "OK")
	WriteError(w, "ERR x")
	WriteInt(w, 7)
	WriteBulk(w, "hi")
	WriteNull(w)
	w.Flush()
	want := "+OK\r\n-ERR x\r\n:7\r\n$2\r\nhi\r\n$-1\r\n"
	if b.String() != want {
		t.Fatalf("got %q, want %q", b.String(), want)
	}
}
