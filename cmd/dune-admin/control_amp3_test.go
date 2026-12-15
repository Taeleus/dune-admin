package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAMP3MonitoringCommand(t *testing.T) {
	t.Parallel()
	c := &ampControl{ampUser: "amp", container: "amp3-shard-example", useContainer: true}
	cmd := c.amp3MonitorCommand("logs")
	for _, want := range []string{"sudo -n -H -u", "/usr/local/libexec/dune-admin-amp3-monitor", "amp3-shard-example", "logs"} {
		if !strings.Contains(cmd, want) {
			t.Errorf("missing %q in %q", want, cmd)
		}
	}
	if strings.Contains(cmd, "sudo -i") {
		t.Fatal("AMP 3 service account has no login shell")
	}
}

func TestAMP3MonitoringFailure(t *testing.T) {
	t.Parallel()
	c := &ampControl{ampUser: "amp", container: "amp3-shard-example", useContainer: true}
	e := &fakeAMPExecutor{out: "permission denied", err: errors.New("exit status 1")}
	if _, err := c.listGameProcesses(e); err == nil {
		t.Fatal("permission failure must not be reported as an empty healthy server")
	}
}

func TestAMP3LifecycleDisabled(t *testing.T) {
	t.Parallel()
	c := &ampControl{ampUser: "amp", instance: "example", container: "amp3-shard-example", useContainer: true}
	for _, action := range []string{"start", "stop", "restart", "update"} {
		e := &fakeAMPExecutor{}
		if _, err := c.ExecCommand(context.Background(), e, action); err == nil || e.cmd != "" {
			t.Fatalf("%s must remain under AMP 3 control", action)
		}
	}
}

func TestAMP3EmptyStatus(t *testing.T) {
	// GetStatus reads globalDB, so this test must run serially.
	c := &ampControl{ampUser: "amp", container: "amp3-shard-example", useContainer: true}
	e := &fakeAMPExecutor{}
	status, err := c.GetStatus(context.Background(), e)
	if err != nil || status.Phase == "Running" {
		t.Fatalf("empty process list must not report running: %+v, %v", status, err)
	}
}

func TestAMP3LegacyIsolation(t *testing.T) {
	t.Parallel()
	c := &ampControl{ampUser: "amp", container: "AMP_Dune01", useContainer: true}
	if c.isAMP3() || !strings.Contains(c.wrapInContainer("ls"), "sudo -i -u amp") {
		t.Fatal("legacy AMP command changed")
	}
}

func TestAMP3MonitorAutoSelector(t *testing.T) {
	t.Parallel()
	c := &ampControl{ampUser: "amp", container: "amp3-shard-auto", useContainer: true}
	e := &fakeAMPExecutor{out: "123 /srv/DuneSandboxServer-Linux-Shipping DuneSandbox Hagga -Port=7777 -PartitionIndex=3"}
	procs, err := c.listGameProcesses(e)
	if err != nil || len(procs) != 1 || !strings.Contains(e.cmd, "amp3-shard-auto") || !strings.Contains(e.cmd, "processes") {
		t.Fatalf("auto discovery: %+v, %v, %s", procs, err, e.cmd)
	}
}

func TestAMP3LogDiscovery(t *testing.T) {
	t.Parallel()
	c := &ampControl{ampUser: "amp", container: "amp3-shard-auto", useContainer: true}
	e := &fakeAMPExecutor{out: "server.log\nignore.txt"}
	logs, err := c.ListLogSources(context.Background(), e)
	if err != nil || len(logs) != 1 || logs[0].Name != "server.log" || !strings.Contains(e.cmd, "logs") {
		t.Fatalf("logs: %+v, %v, %s", logs, err, e.cmd)
	}
}

func TestAMP3DirectorReadiness(t *testing.T) {
	// GetStatus accesses globalDB, so keep this test serial.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"singleServerMaps":{"Overmap":{"partition":{"partitionId":2},"lastServerState":{"partitionId":2,"ready":true}}},"dimensionMaps":{"Survival":{"serversByDimension":{"0":{"partition":{"partitionId":1},"lastServerState":{"partitionId":1,"ready":false}}}}}}`))
	}))
	defer srv.Close()
	c := &ampControl{ampUser: "amp", container: "amp3-shard-auto", useContainer: true, directorURL: srv.URL}
	e := &fnExecutor{fn: func(cmd string) (string, error) {
		if strings.Contains(cmd, "processes") {
			return psLineFor(123, "Overmap", 7783, 2) + "\n" + psLineFor(124, "Survival_1", 7784, 1), nil
		}
		return "", nil
	}}
	st, err := c.GetStatus(context.Background(), e)
	if err != nil || len(st.Servers) != 2 {
		t.Fatalf("status: %+v, %v", st, err)
	}
	if !st.Servers[0].Ready || st.Servers[1].Ready {
		t.Fatalf("incorrect readiness: %+v", st.Servers)
	}
}

func TestAMP3ReadinessRequiresMatchingPartition(t *testing.T) {
	t.Parallel()
	for _, input := range []string{
		`{"lastServerState":null}`,
		`{"lastServerState":{"partitionId":3,"ready":true}}`,
		`{"lastServerState":{"partitionId":2,"ready":"true"}}`,
		`{"lastServerState":{"ready":true}}`,
	} {
		var raw map[string]any
		if err := json.Unmarshal([]byte(input), &raw); err != nil {
			t.Fatal(err)
		}
		if directorPartitionReady(raw, 2) {
			t.Errorf("false ready report: %s", input)
		}
	}
}

func TestAMP3DirectorConfigReadOnly(t *testing.T) {
	t.Parallel()
	c := &ampControl{ampUser: "amp", container: "amp3-shard-auto", useContainer: true}
	e := &fakeAMPExecutor{out: "[Battlegroup]\nExample=1"}
	path, content, err := c.readDirectorConfig(e)
	if err != nil || path != "/amp/duneawakening/server/state/director_config.ini" || content != e.out || !strings.Contains(e.cmd, "director-config") {
		t.Fatalf("config: %s, %q, %v, %s", path, content, err, e.cmd)
	}
	e.cmd = ""
	if _, err := c.writeDirectorConfig(e, "Example=2"); err == nil || e.cmd != "" {
		t.Fatal("AMP 3 config writes must remain disabled")
	}
}
