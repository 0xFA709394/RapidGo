package cli

import (
	"errors"
	"testing"
)

func TestCommandParsing(t *testing.T) {
	var name, format string
	var count uint64
	var gotArgs []string
	root := &Command{Use: "app"}
	cmd := &Command{Use: "run <file>", Args: ExactArgs(1), RunE: func(_ *Command, args []string) error {
		gotArgs = args
		return nil
	}}
	cmd.Flags().StringVar(&name, "name", "default", "name")
	cmd.Flags().StringVar(&format, "format", "text", "format")
	cmd.Flags().Uint64Var(&count, "count", 1, "count")
	root.AddCommand(cmd)
	root.SetArgs([]string{"run", "input.txt", "--name=alice", "--count", "3", "--format", "json"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if name != "alice" || format != "json" || count != 3 || len(gotArgs) != 1 || gotArgs[0] != "input.txt" {
		t.Fatalf("parsed name=%q format=%q count=%d args=%v", name, format, count, gotArgs)
	}

	cmd2 := &Command{Use: "req"}
	var token string
	cmd2.Flags().StringVar(&token, "token", "", "token")
	if err := cmd2.Flags().MarkFlagRequired("token"); err != nil {
		t.Fatal(err)
	}
	cmd2.RunE = func(*Command, []string) error { return nil }
	if err := cmd2.Execute(); err == nil {
		t.Fatal("missing required flag should fail")
	}
	cmd2.SetArgs([]string{"--token", "x"})
	if err := cmd2.Execute(); err != nil || token != "x" {
		t.Fatalf("required flag = %q %v", token, err)
	}
}

func TestCommandErrorsAndHelp(t *testing.T) {
	root := &Command{Use: "app"}
	child := &Command{Use: "child", RunE: func(*Command, []string) error { return errors.New("boom") }}
	root.AddCommand(child)
	root.SetArgs([]string{"missing"})
	if err := root.Execute(); err == nil {
		t.Fatal("unknown command should fail")
	}
	child.SetArgs([]string{"--unknown"})
	if err := child.Execute(); err == nil {
		t.Fatal("unknown flag should fail")
	}
	child.SetArgs([]string{"--help"})
	if err := child.Execute(); err != nil {
		t.Fatal(err)
	}
	cmd := &Command{Use: "x", Args: ExactArgs(2), Run: func(*Command, []string) {}}
	cmd.SetArgs([]string{"only-one"})
	if err := cmd.Execute(); err == nil {
		t.Fatal("arg count should fail")
	}
	var value string
	cmd = &Command{Use: "x", Run: func(*Command, []string) {}}
	cmd.Flags().StringVar(&value, "v", "", "v")
	cmd.SetArgs([]string{"--", "--v"})
	if err := cmd.Execute(); err != nil || value != "" {
		t.Fatalf("-- should stop flag parsing: %q %v", value, err)
	}
	if err := cmd.Flags().MarkFlagRequired("missing"); err == nil {
		t.Fatal("unknown required flag should fail")
	}
}
