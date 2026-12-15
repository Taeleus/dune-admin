package main

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
)

func TestAMP3DBPort(t *testing.T) {
	t.Parallel()
	c := &ampControl{ampUser: "amp", container: "amp3-shard-auto", useContainer: true}
	for _, tc := range []struct {
		out  string
		err  error
		want int
	}{
		{"15532\n", nil, 15532},
		{"15432", nil, 15432},
		{"65536", nil, 0},
		{"0", nil, 0},
		{"15432\n15532", nil, 0},
		{"15532", errors.New("not running"), 0},
	} {
		e := &fakeAMPExecutor{out: tc.out, err: tc.err}
		port, err := amp3DBPort(e, c)
		if port != tc.want || (err != nil) != (tc.want == 0) || !strings.Contains(e.cmd, "db-port") {
			t.Fatalf("port %q: got %d, %v", tc.out, port, err)
		}
	}
}

type amp3DBDialFixture struct {
	fakeAMPExecutor
	addr string
}

func (e *amp3DBDialFixture) Type() string { return "ssh" }

func (e *amp3DBDialFixture) Dial(_, addr string) (net.Conn, error) {
	e.addr = addr
	return nil, errors.New("fixture: no real database")
}

func TestAMP3PoolRediscoversPort(t *testing.T) {
	t.Parallel()
	c := &ampControl{ampUser: "amp", container: "amp3-shard-auto", useContainer: true}
	e := &amp3DBDialFixture{}
	p, err := amp3PoolConfig(e, c, ServerConfig{DBHost: "127.0.0.1", DBPort: 9999, DBUser: "dune", DBName: "dune", DBSchema: "dune"})
	if err != nil {
		t.Fatal(err)
	}
	if p.ConnConfig.User != "dune" || p.ConnConfig.Database != "dune" || p.ConnConfig.Password != "" {
		t.Fatal("empty password must not corrupt database name")
	}
	for _, port := range []string{"15532", "15432"} {
		e.out = port
		_, _ = p.ConnConfig.DialFunc(context.Background(), "tcp", "127.0.0.1:9999")
		if e.addr != "127.0.0.1:"+port {
			t.Fatalf("dialed %s instead of discovered port %s", e.addr, port)
		}
	}
	e.out = "invalid"
	e.addr = ""
	_, err = p.ConnConfig.DialFunc(context.Background(), "tcp", "127.0.0.1:9999")
	if err == nil || e.addr != "" {
		t.Fatal("invalid discovery must not fall back to a stale port")
	}
}
