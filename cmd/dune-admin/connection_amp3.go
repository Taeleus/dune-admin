package main

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func amp3DBPort(exec Executor, c *ampControl) (int, error) {
	out, err := exec.Exec("timeout 10s " + c.amp3MonitorCommand("db-port"))
	if err != nil {
		return 0, fmt.Errorf("AMP 3 database port discovery failed: %w", err)
	}
	port, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil || port < 1 || port > 65535 {
		return 0, fmt.Errorf("AMP 3 database port discovery returned an invalid port")
	}
	return port, nil
}

// Build from explicit fields rather than interpolating a keyword DSN:
// an empty password or a password containing whitespace must not consume
// the next keyword. AMP 3's DB is loopback-only in the selected shard.
func amp3PoolConfig(exec Executor, c *ampControl, cfg ServerConfig) (*pgxpool.Config, error) {
	if exec == nil {
		return nil, fmt.Errorf("AMP 3 database executor unavailable")
	}
	poolCfg, err := pgxpool.ParseConfig("host=127.0.0.1 port=15432 sslmode=disable")
	if err != nil {
		return nil, err
	}
	poolCfg.ConnConfig.User = cfg.DBUser
	poolCfg.ConnConfig.Password = cfg.DBPass
	poolCfg.ConnConfig.Database = cfg.DBName
	poolCfg.ConnConfig.ConnectTimeout = 15 * time.Second
	poolCfg.ConnConfig.Fallbacks = nil
	poolCfg.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		_, err := conn.Exec(ctx, fmt.Sprintf("SET search_path TO %s, public", pgx.Identifier{cfg.DBSchema}.Sanitize()))
		return err
	}
	poolCfg.ConnConfig.DialFunc = func(ctx context.Context, _, _ string) (net.Conn, error) {
		port, err := amp3DBPort(exec, c)
		if err != nil {
			return nil, err
		}
		addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
		if exec.Type() == "local" {
			return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
		}
		return exec.Dial("tcp", addr)
	}
	return poolCfg, nil
}

func connectAMP3DB(ctx context.Context, exec Executor, c *ampControl, cfg ServerConfig) (*pgxpool.Pool, error) {
	poolCfg, err := amp3PoolConfig(exec, c, cfg)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return pool, nil
}
