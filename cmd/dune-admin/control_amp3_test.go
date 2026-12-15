package main

import (
	"context"
	"errors"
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
