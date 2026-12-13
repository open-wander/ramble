package nomad

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fakeCLIs puts scripts named after each CLI on PATH. Each records its name,
// arguments, the address variables and the job file it was given in a file
// in the returned directory, then exits with the given status. PATH holds only
// these scripts, so they use shell built-ins and real binaries can't interfere.
func fakeCLIs(t *testing.T, exitCode string, names ...string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake CLIs are shell scripts")
	}
	dir := t.TempDir()
	for _, name := range names {
		script := "#!/bin/sh\n" +
			"out=\"" + filepath.Join(dir, "calls") + "\"\n" +
			"echo \"" + name + " $1 $2\" >> \"$out\"\n" +
			"echo \"WANDER_ADDR=$WANDER_ADDR NOMAD_ADDR=$NOMAD_ADDR\" >> \"$out\"\n" +
			"while IFS= read -r l || [ -n \"$l\" ]; do echo \"$l\"; done < \"$3\" >> \"$out\"\n" +
			"[ " + exitCode + " -eq 0 ] || echo \"bad job\" >&2\n" +
			"exit " + exitCode + "\n"
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	return dir
}

func readCalls(t *testing.T, dir string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestFindCLI(t *testing.T) {
	tests := []struct {
		name      string
		installed []string
		want      CLI
		wantErr   bool
	}{
		{"wander only", []string{"wander"}, Wander, false},
		{"nomad only", []string{"nomad"}, Nomad, false},
		{"both prefers wander", []string{"nomad", "wander"}, Wander, false},
		{"neither", nil, "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fakeCLIs(t, "0", tt.installed...)
			got, err := FindCLI()
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("FindCLI() = %q, want %q", got, tt.want)
			}
			if tt.wantErr && !strings.Contains(err.Error(), "wander") {
				t.Errorf("error %q does not mention wander", err)
			}
		})
	}
}

func TestSubmitAndValidateCallTheChosenCLI(t *testing.T) {
	const job = `job "example" {}`
	for _, c := range []CLI{Wander, Nomad} {
		t.Run(string(c), func(t *testing.T) {
			dir := fakeCLIs(t, "0", "wander", "nomad")
			t.Setenv("WANDER_ADDR", "http://from-env:4646")
			t.Setenv("NOMAD_ADDR", "http://from-env:4646")

			if err := c.Submit(job, "http://cluster:4646"); err != nil {
				t.Fatalf("Submit: %v", err)
			}
			if err := c.Validate(job, ""); err != nil {
				t.Fatalf("Validate: %v", err)
			}

			got := readCalls(t, dir)
			want := string(c) + " job run\n" +
				"WANDER_ADDR=http://cluster:4646 NOMAD_ADDR=http://cluster:4646\n" + job + "\n" +
				string(c) + " job validate\n" +
				"WANDER_ADDR=http://from-env:4646 NOMAD_ADDR=http://from-env:4646\n" + job + "\n"
			if got != want {
				t.Errorf("calls:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}

func TestValidateReportsCLIError(t *testing.T) {
	fakeCLIs(t, "1", "wander")
	err := Wander.Validate(`job "x" {}`, "")
	if err == nil || !strings.Contains(err.Error(), "bad job") {
		t.Fatalf("Validate error = %v, want the CLI's stderr", err)
	}
}

func TestSubmitRemovesTempFile(t *testing.T) {
	fakeCLIs(t, "0", "wander")
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	if err := Wander.Submit(`job "x" {}`, ""); err != nil {
		t.Fatal(err)
	}
	left, _ := filepath.Glob(filepath.Join(tmp, "ramble-job-*"))
	if len(left) != 0 {
		t.Errorf("temp job files left behind: %v", left)
	}
}

func TestCommandRejectsUnknownInput(t *testing.T) {
	if _, err := Wander.command("stop", "/tmp/x", ""); err == nil {
		t.Error("command accepted subcommand stop")
	}
	if _, err := CLI("sh").command("run", "/tmp/x", ""); err == nil {
		t.Error("command accepted executable sh")
	}
}
