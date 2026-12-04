package resp

import (
	"bufio"
	"errors"
	"io"
	"strconv"
)

var (
	ErrProtocol = errors.New("resp: protocol error")
	ErrTooLarge = errors.New("resp: request too large")
)

const (
	maxArgs   = 16
	maxDigits = 9
)

type Reader struct {
	br      *bufio.Reader
	maxSize int
}

func NewReader(r io.Reader, maxSize int) *Reader {
	return &Reader{br: bufio.NewReader(r), maxSize: maxSize}
}

func (r *Reader) Wait() error {
	_, err := r.br.Peek(1)
	return err
}

func (r *Reader) ReadRequest() ([]string, error) {
	line, err := readLine(r.br)
	if err != nil {
		return nil, err
	}
	if len(line) == 0 || line[0] != '*' {
		return nil, ErrProtocol
	}
	n, err := parseCount(line[1:])
	if err != nil {
		return nil, err
	}
	if n < 1 || n > maxArgs {
		return nil, ErrProtocol
	}
	args := make([]string, n)
	total := 0
	for i := range args {
		line, err := readLine(r.br)
		if err != nil {
			return nil, err
		}
		if len(line) == 0 || line[0] != '$' {
			return nil, ErrProtocol
		}
		size, err := parseCount(line[1:])
		if err != nil {
			return nil, err
		}
		if size > r.maxSize || total+size > r.maxSize {
			return nil, ErrTooLarge
		}
		total += size
		buf := make([]byte, size+2)
		if _, err := io.ReadFull(r.br, buf); err != nil {
			return nil, err
		}
		if buf[size] != '\r' || buf[size+1] != '\n' {
			return nil, ErrProtocol
		}
		args[i] = string(buf[:size])
	}
	return args, nil
}

func readLine(br *bufio.Reader) ([]byte, error) {
	line, err := br.ReadSlice('\n')
	if err != nil {
		if errors.Is(err, bufio.ErrBufferFull) {
			return nil, ErrProtocol
		}
		return nil, err
	}
	if len(line) < 2 || line[len(line)-2] != '\r' {
		return nil, ErrProtocol
	}
	return line[:len(line)-2], nil
}

func parseCount(b []byte) (int, error) {
	if len(b) == 0 || len(b) > maxDigits {
		return 0, ErrProtocol
	}
	n := 0
	for _, c := range b {
		if c < '0' || c > '9' {
			return 0, ErrProtocol
		}
		n = n*10 + int(c-'0')
	}
	return n, nil
}

func WriteSimple(w *bufio.Writer, s string) {
	w.WriteByte('+')
	w.WriteString(s)
	w.WriteString("\r\n")
}

func WriteError(w *bufio.Writer, s string) {
	w.WriteByte('-')
	w.WriteString(s)
	w.WriteString("\r\n")
}

func WriteInt(w *bufio.Writer, n int64) {
	w.WriteByte(':')
	w.WriteString(strconv.FormatInt(n, 10))
	w.WriteString("\r\n")
}

func WriteBulk(w *bufio.Writer, s string) {
	w.WriteByte('$')
	w.WriteString(strconv.Itoa(len(s)))
	w.WriteString("\r\n")
	w.WriteString(s)
	w.WriteString("\r\n")
}

func WriteNull(w *bufio.Writer) {
	w.WriteString("$-1\r\n")
}

func WriteCommand(w *bufio.Writer, args ...string) {
	w.WriteByte('*')
	w.WriteString(strconv.Itoa(len(args)))
	w.WriteString("\r\n")
	for _, a := range args {
		WriteBulk(w, a)
	}
}

type Reply struct {
	Kind byte
	Str  string
	Int  int64
	Null bool
}

func ReadReply(br *bufio.Reader, maxBulk int) (Reply, error) {
	line, err := readLine(br)
	if err != nil {
		return Reply{}, err
	}
	if len(line) == 0 {
		return Reply{}, ErrProtocol
	}
	switch line[0] {
	case '+', '-':
		return Reply{Kind: line[0], Str: string(line[1:])}, nil
	case ':':
		n, err := strconv.ParseInt(string(line[1:]), 10, 64)
		if err != nil {
			return Reply{}, ErrProtocol
		}
		return Reply{Kind: ':', Int: n}, nil
	case '$':
		if string(line[1:]) == "-1" {
			return Reply{Kind: '$', Null: true}, nil
		}
		size, err := parseCount(line[1:])
		if err != nil {
			return Reply{}, err
		}
		if size > maxBulk {
			return Reply{}, ErrTooLarge
		}
		buf := make([]byte, size+2)
		if _, err := io.ReadFull(br, buf); err != nil {
			return Reply{}, err
		}
		if buf[size] != '\r' || buf[size+1] != '\n' {
			return Reply{}, ErrProtocol
		}
		return Reply{Kind: '$', Str: string(buf[:size])}, nil
	}
	return Reply{}, ErrProtocol
}
