package isolationtest

import (
	"bufio"
	"context"
	"encoding/binary"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Reply is what a fake server answers.
type Reply int

const (
	// WellFormed is the reply of a healthy server.
	WellFormed Reply = iota
	// Oversized announces a size no reply has.
	Oversized
	// Truncated is cut before what it announces.
	Truncated
)

// hugeCount is the count an oversized reply announces.
const hugeCount = 1 << 50

// Listen serves every connection with serve until the test ends, and returns
// the port on 127.0.0.1.
func Listen(t *testing.T, serve func(net.Conn)) int {
	t.Helper()

	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })

	go func() {
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}

			go func() {
				defer func() { _ = conn.Close() }()

				serve(conn)
			}()
		}
	}()

	_, port, err := net.SplitHostPort(listener.Addr().String())
	require.NoError(t, err)

	number, err := strconv.Atoi(port)
	require.NoError(t, err)

	return number
}

// mysqlPacket frames a payload of the MySQL protocol.
func mysqlPacket(seq byte, payload ...byte) []byte {
	size := len(payload)

	return append([]byte{byte(size), byte(size >> 8), byte(size >> 16), seq}, payload...)
}

// MySQL speaks enough of the MySQL protocol for a login, a ping and a query
// whose result is one row holding 1. The reply is the one to the query.
func MySQL(reply Reply) func(net.Conn) {
	const (
		comQuit, comQuery = 0x01, 0x03
		statusAutocommit  = 2
	)

	greeting := []byte("\x0a8.0.0-acme\x00\x01\x00\x00\x00saltsalt\x00")
	// Protocol 4.1, secure connection, long password, plugin auth.
	greeting = append(greeting, 0x01, 0x82, 0x21, statusAutocommit, 0, 0x08, 0, 21)
	greeting = append(greeting, make([]byte, 10)...)
	greeting = append(greeting, "saltsaltsalt\x00mysql_native_password\x00"...)
	okPacket := []byte{0, 0, 0, statusAutocommit, 0, 0, 0}

	return func(conn net.Conn) {
		_, _ = conn.Write(mysqlPacket(0, greeting...))

		if _, err := readMySQLPacket(conn); err != nil {
			return
		}

		_, _ = conn.Write(mysqlPacket(2, okPacket...))

		for {
			command, err := readMySQLPacket(conn)
			if err != nil || len(command) == 0 || command[0] == comQuit {
				return
			}

			if command[0] != comQuery {
				_, _ = conn.Write(mysqlPacket(1, okPacket...))

				continue
			}

			_, _ = conn.Write(mysqlResult(reply))

			if reply == Truncated {
				return
			}
		}
	}
}

func readMySQLPacket(conn net.Conn) ([]byte, error) {
	header := make([]byte, 4)
	if _, err := io.ReadFull(conn, header); err != nil {
		return nil, err
	}

	payload := make([]byte, int(header[0])|int(header[1])<<8|int(header[2])<<16)
	_, err := io.ReadFull(conn, payload)

	return payload, err
}

func mysqlResult(reply Reply) []byte {
	switch reply {
	case Oversized:
		return mysqlPacket(1, binary.LittleEndian.AppendUint64([]byte{0xfe}, hugeCount)...)
	case Truncated:
		return []byte{200, 0, 0, 1, 1}
	case WellFormed:
	}

	column := []byte("\x03def\x00\x00\x00\x011\x00\x0c\x3f\x00\x01\x00\x00\x00\x08\x81\x00\x00\x00\x00")
	eof := []byte{0xfe, 0, 0, 2, 0}
	out := mysqlPacket(1, 1)
	out = append(out, mysqlPacket(2, column...)...)
	out = append(out, mysqlPacket(3, eof...)...)
	out = append(out, mysqlPacket(4, 1, '1')...)

	return append(out, mysqlPacket(5, eof...)...)
}

// Redis answers HELLO, PING and the setup commands of a client. The reply is
// the one to HELLO.
func Redis(reply Reply) func(net.Conn) {
	const hello = "hello"

	return func(conn net.Conn) {
		src := bufio.NewReader(conn)

		for {
			command, err := readRESPCommand(src)
			if err != nil {
				return
			}

			switch {
			case command == hello && reply == Oversized:
				_, _ = io.WriteString(conn, "%"+strconv.Itoa(1<<30)+"\r\n")
			case command == hello && reply == Truncated:
				_, _ = io.WriteString(conn, "%3\r\n$6\r\nser")

				return
			case command == hello:
				_, _ = io.WriteString(conn, "%2\r\n$6\r\nserver\r\n$5\r\nredis\r\n$5\r\nproto\r\n:3\r\n")
			case command == "ping":
				_, _ = io.WriteString(conn, "+PONG\r\n")
			default:
				_, _ = io.WriteString(conn, "+OK\r\n")
			}
		}
	}
}

// readRESPCommand reads a command and returns its name.
func readRESPCommand(src *bufio.Reader) (string, error) {
	number := func() (int, error) {
		line, err := src.ReadString('\n')
		if err != nil {
			return 0, err
		}

		return strconv.Atoi(strings.TrimSpace(line)[1:])
	}

	count, err := number()
	if err != nil {
		return "", err
	}

	name := ""

	for i := range count {
		size, err := number()
		if err != nil {
			return "", err
		}

		arg := make([]byte, size+len("\r\n"))
		if _, err = io.ReadFull(src, arg); err != nil {
			return "", err
		}

		if i == 0 {
			name = strings.ToLower(string(arg[:size]))
		}
	}

	return name, nil
}

// ClickHouse speaks enough of the native protocol for a handshake, a ping and
// a query whose result is one row holding 1. The reply is the one to the query.
func ClickHouse(reply Reply) func(net.Conn) {
	const (
		clientHello, clientQuery, clientPing          = 0, 1, 4
		serverHello, serverData, serverPong, endOfAll = 0, 1, 4, 5
		revision                                      = 54058
	)

	hello := append([]byte{serverHello}, "\x04acme\x18\x01"...)
	hello = append(binary.AppendUvarint(hello, revision), "\x03UTC"...)

	// A nameless table, the block info, then the columns and the rows.
	block := []byte{serverData, 0, 1, 0, 2, 0xff, 0xff, 0xff, 0xff, 0}

	switch reply {
	case WellFormed:
		block = append(block, "\x01\x01\x011\x05UInt8\x01"...)
		block = append(block, endOfAll)
	case Oversized:
		block = append(binary.AppendUvarint(block, hugeCount), 1)
	case Truncated:
		block = append(block, "\x01\x01\x011\x05UI"...)
	}

	return func(conn net.Conn) {
		buf := make([]byte, 64<<10)

		// The client waits for each reply, so a read starts with the kind of
		// what it sent. The data block that follows a query is left alone.
		for {
			if _, err := conn.Read(buf); err != nil {
				return
			}

			switch buf[0] {
			case clientHello:
				_, _ = conn.Write(hello)
			case clientPing:
				_, _ = conn.Write([]byte{serverPong})
			case clientQuery:
				_, _ = conn.Write(block)

				if reply == Truncated {
					return
				}
			}
		}
	}
}

// FTP takes any account and lists any path. The reply is the listing: one
// entry, entries without end, or half an entry before the server hangs up.
func FTP(reply Reply) func(net.Conn) {
	return func(conn net.Conn) { serveFTP(conn, reply) }
}

func serveFTP(conn net.Conn, listing Reply) {
	src := bufio.NewReader(conn)
	reply := func(line string) { _, _ = io.WriteString(conn, line+"\r\n") }

	var data net.Listener

	reply("220 acme")

	for {
		line, err := src.ReadString('\n')
		if err != nil {
			return
		}

		command, _, _ := strings.Cut(strings.TrimSpace(line), " ")

		switch strings.ToUpper(command) {
		case "USER":
			reply("331 password please")
		case "PASS":
			reply("230 welcome")
		case "EPSV":
			data, err = (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
			if err != nil {
				return
			}

			_, port, _ := net.SplitHostPort(data.Addr().String())
			reply("229 Entering Extended Passive Mode (|||" + port + "|)")
		case "LIST", "MLSD", "NLST":
			reply("150 here it comes")
			sendListing(data, listing)

			if listing == Truncated {
				return
			}

			reply("226 done")
		default:
			reply("200 ok")
		}
	}
}

// sendListing answers on the data connection.
func sendListing(data net.Listener, listing Reply) {
	if data == nil {
		return
	}

	defer func() { _ = data.Close() }()

	conn, err := data.Accept()
	if err != nil {
		return
	}

	defer func() { _ = conn.Close() }()

	const entry = "-rw-r--r-- 1 u g 4 Jan 01 00:00 a.txt\r\n"

	switch listing {
	case WellFormed:
		_, _ = io.WriteString(conn, entry)
	case Truncated:
		_, _ = io.WriteString(conn, entry[:len(entry)/2])
	case Oversized:
		// Until the client hangs up.
		entries := []byte(strings.Repeat(entry, 1000))
		for err == nil {
			_, err = conn.Write(entries)
		}
	}
}
