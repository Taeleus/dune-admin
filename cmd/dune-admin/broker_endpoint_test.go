package main

import "testing"

func TestBrokerEndpointTransport(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		input    string
		fallback bool
		wantAddr string
		wantTLS  bool
	}{
		{"127.0.0.1:5672", false, "127.0.0.1:5672", false},
		{"127.0.0.1:5673", true, "127.0.0.1:5673", true},
		{"amqp://127.0.0.1:5672", true, "127.0.0.1:5672", false},
		{"amqps://127.0.0.1:5673", false, "127.0.0.1:5673", true},
	} {
		addr, tls, err := brokerEndpoint(tc.input, tc.fallback)
		if err != nil || addr != tc.wantAddr || tls != tc.wantTLS {
			t.Errorf("%q: got %q, %v, %v", tc.input, addr, tls, err)
		}
	}
}

func TestBrokerEndpointRejectsEmbeddedCredentials(t *testing.T) {
	t.Parallel()
	for _, input := range []string{"amqp://user:pass@host:5672", "https://host:5672", "amqps://host:5673/other", "host", "host:nope"} {
		if _, _, err := brokerEndpoint(input, false); err == nil {
			t.Errorf("accepted invalid endpoint %q", input)
		}
	}
}
