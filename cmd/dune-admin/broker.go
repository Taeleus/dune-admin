package main

import (
	"crypto/tls"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// brokerCredentials returns the configured AMQP username and password.
// Both BROKER_USER and BROKER_PASS (or config equivalents) are required.
func brokerCredentials() (user, pass string, err error) {
	user = brokerUser
	pass = brokerPass
	if user == "" || pass == "" {
		return "", "", fmt.Errorf("broker credentials are required: set BROKER_USER and BROKER_PASS")
	}
	return user, pass, nil
}

// brokerEndpoint accepts the legacy host:port format or an explicit transport
// scheme. No credentials, vhost, query, or fragment may be embedded in an address.
func brokerEndpoint(raw string, fallbackTLS bool) (string, bool, error) {
	addr := raw
	useTLS := fallbackTLS
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
			return "", false, fmt.Errorf("invalid broker endpoint")
		}
		switch u.Scheme {
		case "amqp":
			useTLS = false
		case "amqps":
			useTLS = true
		default:
			return "", false, fmt.Errorf("unsupported broker transport")
		}
		addr = u.Host
	}
	host, port, err := net.SplitHostPort(addr)
	n, portErr := strconv.Atoi(port)
	if err != nil || host == "" || portErr != nil || n < 1 || n > 65535 || strings.ContainsAny(host, "@/?# \t\r\n") {
		return "", false, fmt.Errorf("invalid broker host or port")
	}
	return addr, useTLS, nil
}

// dialAMQP connects to an AMQP broker at addr. TCP is routed through the
// global executor so it works for both direct and SSH-tunnelled connections.
func dialAMQP(addr, user, pass string, useTLS bool) (*amqp.Connection, error) {
	addr, useTLS, err := brokerEndpoint(addr, useTLS)
	if err != nil {
		return nil, err
	}
	cfg := amqp.Config{
		SASL: []amqp.Authentication{
			&amqp.PlainAuth{Username: user, Password: pass},
		},
		Vhost:     "/",
		Locale:    "en_US",
		Heartbeat: 10 * time.Second,
		Dial: func(_, _ string) (net.Conn, error) {
			if globalExecutor != nil {
				return globalExecutor.Dial("tcp", addr)
			}
			if globalSSH != nil {
				return globalSSH.Dial("tcp", addr)
			}
			return net.Dial("tcp", addr)
		},
	}
	if useTLS {
		cfg.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
		return amqp.DialConfig("amqps://"+addr+"/", cfg)
	}
	return amqp.DialConfig("amqp://"+addr+"/", cfg)
}

// checkBrokerLogin performs only the AMQP handshake and closes the connection.
// It does not declare queues, consume messages, publish, or change permissions.
func checkBrokerLogin(label, addr, user, pass string, fallbackTLS bool) error {
	if addr == "" {
		return fmt.Errorf("%s: broker endpoint is required", label)
	}
	if user == "" || pass == "" {
		return fmt.Errorf("%s: broker username and password are required", label)
	}
	conn, err := dialAMQP(addr, user, pass, fallbackTLS)
	if err != nil {
		return fmt.Errorf("%s: AMQP login failed: %w", label, err)
	}
	_ = conn.Close()
	return nil
}

// runBrokerLoginChecks uses the CLI/env settings only, not the server registry.
// An omitted endpoint is skipped so either broker can be tested independently.
func runBrokerLoginChecks() error {
	if brokerGameAddr == "" && brokerAdminAddr == "" {
		return fmt.Errorf("set at least one broker endpoint")
	}
	for _, endpoint := range []struct {
		label string
		addr  string
	}{
		{"game", brokerGameAddr},
		{"admin", brokerAdminAddr},
	} {
		if endpoint.addr == "" {
			continue
		}
		if err := checkBrokerLogin(endpoint.label, endpoint.addr, brokerUser, brokerPass, brokerTLS); err != nil {
			return err
		}
		fmt.Printf("%s: AMQP login succeeded\n", endpoint.label)
	}
	return nil
}
