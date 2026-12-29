package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// Check types the load is made of. http runs in the server's own process;
// redis runs in a child process, like every database check.
const (
	typeHTTP  = "http"
	typeRedis = "redis"
)

// startRedisServer answers what a Redis check asks, after latency for its PING.
func startRedisServer(ctx context.Context, latency time.Duration) (net.Listener, error) {
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}

	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}

			go serveRedis(conn, latency)
		}
	}()

	return listener, nil
}

// serveRedis answers each command: an array of strings, "*2\r\n$4\r\nPING\r\n…".
func serveRedis(conn net.Conn, latency time.Duration) {
	defer func() { _ = conn.Close() }()

	src := bufio.NewReader(conn)

	for {
		var count, size int
		if _, err := fmt.Fscanf(src, "*%d\r\n", &count); err != nil {
			return
		}

		command := ""

		for i := range count {
			if _, err := fmt.Fscanf(src, "$%d\r\n", &size); err != nil {
				return
			}

			arg := make([]byte, size+len("\r\n"))
			if _, err := io.ReadFull(src, arg); err != nil {
				return
			}

			if i == 0 {
				command = strings.ToLower(string(arg[:size]))
			}
		}

		reply := "+OK\r\n"

		switch command {
		case "hello":
			reply = "-ERR unknown command\r\n"
		case "ping":
			time.Sleep(latency)

			reply = "+PONG\r\n"
		}

		if _, err := io.WriteString(conn, reply); err != nil {
			return
		}
	}
}

// createRedisChecks creates the checks one by one: the bulk endpoint of the
// test API only knows URLs.
func createRedisChecks(ctx context.Context, apiURL, token string, count int, period string, port int) error {
	for i := range count {
		body, err := json.Marshal(map[string]any{
			"type": typeRedis, "name": fmt.Sprintf("loadgen-%d", i), "slug": fmt.Sprintf("loadgen-%d", i),
			"period": period, "config": map[string]any{"host": "127.0.0.1", "port": port},
		})
		if err != nil {
			return err
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodPost,
			apiURL+"/api/v1/orgs/"+benchOrg+"/checks", bytes.NewReader(body))
		if err != nil {
			return err
		}

		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")

		resp, err := httpClient.Do(req)
		if err != nil {
			return err
		}

		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
			return fmt.Errorf("creating a redis check returned %d: %s", resp.StatusCode, raw)
		}
	}

	return nil
}

// createLoad starts the target of the check type and creates its checks. The
// returned func stops the target.
func createLoad(ctx context.Context, opts runOpts, token string) (func(), error) {
	if opts.checkType != typeRedis {
		target := startTargetServer(opts.targetLatency)

		return target.Close, bulkCreateChecks(ctx, opts.apiURL, token, opts.nChecks, opts.period, target.URL)
	}

	target, err := startRedisServer(ctx, opts.targetLatency)
	if err != nil {
		return func() {}, err
	}

	port := target.Addr().(*net.TCPAddr).Port //nolint:forcetypeassert // A TCP listener.

	return func() { _ = target.Close() }, createRedisChecks(ctx, opts.apiURL, token, opts.nChecks, opts.period, port)
}
