package cmd

import (
	"testing"

	"github.com/spf13/cobra"
)

// TestAddrFlags checks --addr on every command that submits or validates a
// job, and that the older --nomad-addr still sets the same value.
func TestAddrFlags(t *testing.T) {
	commands := []struct {
		cmd  *cobra.Command
		addr *string
	}{
		{jobRunCmd, &jobRunAddr},
		{jobValidateCmd, &jobValidateAddr},
		{packRunCmd, &runAddr},
	}
	for _, c := range commands {
		for _, flag := range []string{"--addr", "--nomad-addr"} {
			t.Run(c.cmd.CommandPath()+" "+flag, func(t *testing.T) {
				*c.addr = ""
				t.Cleanup(func() { *c.addr = "" })
				if err := c.cmd.ParseFlags([]string{flag, "http://cluster:4646"}); err != nil {
					t.Fatal(err)
				}
				if *c.addr != "http://cluster:4646" {
					t.Errorf("%s set address %q", flag, *c.addr)
				}
			})
		}
		if f := c.cmd.Flags().Lookup("nomad-addr"); f == nil || f.Deprecated == "" {
			t.Errorf("%s: --nomad-addr should be kept and marked deprecated", c.cmd.CommandPath())
		}
	}
}
