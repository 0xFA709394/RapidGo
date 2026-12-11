package cli

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Command 是内置的命令行命令/子命令。
type Command struct {
	Use     string
	Short   string
	Long    string
	Example string

	Args func([]string) error
	RunE func(*Command, []string) error
	Run  func(*Command, []string)

	SilenceUsage  bool
	SilenceErrors bool

	parent   *Command
	children []*Command
	flags    *FlagSet
	args     []string
}

// ExactArgs 要求恰好 n 个位置参数。
func ExactArgs(n int) func([]string) error {
	return func(args []string) error {
		if len(args) != n {
			return fmt.Errorf("需要 %d 个参数，实际 %d 个", n, len(args))
		}
		return nil
	}
}

// AddCommand 注册子命令。
func (c *Command) AddCommand(children ...*Command) {
	for _, child := range children {
		if child == nil {
			continue
		}
		child.parent = c
		c.children = append(c.children, child)
	}
}

// Flags 返回命令的 FlagSet。
func (c *Command) Flags() *FlagSet {
	if c.flags == nil {
		c.flags = newFlagSet()
	}
	return c.flags
}

// MarkFlagRequired 标记必填选项。
func (c *Command) MarkFlagRequired(name string) error { return c.Flags().MarkFlagRequired(name) }

// SetArgs 设置执行参数（测试/嵌入式调用）。
func (c *Command) SetArgs(args []string) { c.args = append([]string(nil), args...) }

// Execute 执行命令。
func (c *Command) Execute() error {
	args := c.args
	if args == nil {
		args = os.Args[1:]
	}
	return c.execute(args)
}

func (c *Command) execute(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "help", "-h", "--help":
			c.printHelp()
			return nil
		}
	}
	if len(c.children) > 0 && len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		if child := c.findChild(args[0]); child != nil {
			return child.execute(args[1:])
		}
	}
	if len(c.children) > 0 && c.RunE == nil && c.Run == nil {
		if len(args) == 0 {
			c.printHelp()
			return nil
		}
		return fmt.Errorf("未知子命令 %q", args[0])
	}
	positionals, help, err := c.Flags().parse(args)
	if err != nil {
		return err
	}
	if help {
		c.printHelp()
		return nil
	}
	if c.Args != nil {
		if err := c.Args(positionals); err != nil {
			return err
		}
	}
	if c.RunE != nil {
		return c.RunE(c, positionals)
	}
	if c.Run != nil {
		c.Run(c, positionals)
		return nil
	}
	return nil
}

func (c *Command) findChild(name string) *Command {
	for _, child := range c.children {
		if child.name() == name {
			return child
		}
	}
	return nil
}

func (c *Command) name() string {
	fields := strings.Fields(c.Use)
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

func (c *Command) printHelp() {
	if c.Short != "" {
		fmt.Fprintln(os.Stdout, c.Short)
	}
	if c.Long != "" {
		fmt.Fprintln(os.Stdout, c.Long)
	}
	if len(c.children) > 0 {
		fmt.Fprintln(os.Stdout, "\n可用命令:")
		for _, child := range c.children {
			fmt.Fprintf(os.Stdout, "  %-12s %s\n", child.name(), child.Short)
		}
	}
	if c.flags != nil && len(c.flags.defs) > 0 {
		fmt.Fprintln(os.Stdout, "\n参数:")
		for _, def := range c.flags.defs {
			fmt.Fprintf(os.Stdout, "  --%-12s %s\n", def.name, def.usage)
		}
	}
	if c.Example != "" {
		fmt.Fprintln(os.Stdout, "\n示例:")
		fmt.Fprintln(os.Stdout, c.Example)
	}
}

// FlagSet 是简易长选项解析器，支持 --name value / --name=value 与位置参数混排。
type FlagSet struct {
	defs   []*flagDef
	byName map[string]*flagDef
}

type flagDef struct {
	name     string
	usage    string
	value    string
	set      bool
	required bool
	target   any
	kind     string
}

func newFlagSet() *FlagSet { return &FlagSet{byName: map[string]*flagDef{}} }

// StringVar 定义字符串选项。
func (f *FlagSet) StringVar(target *string, name, value, usage string) {
	*target = value
	f.add(&flagDef{name: name, usage: usage, value: value, target: target, kind: "string"})
}

// Uint64Var 定义 uint64 选项。
func (f *FlagSet) Uint64Var(target *uint64, name string, value uint64, usage string) {
	*target = value
	f.add(&flagDef{name: name, usage: usage, value: strconv.FormatUint(value, 10), target: target, kind: "uint64"})
}

func (f *FlagSet) add(def *flagDef) {
	if f.byName == nil {
		f.byName = map[string]*flagDef{}
	}
	if _, exists := f.byName[def.name]; exists {
		panic("cli: duplicate flag " + def.name)
	}
	f.byName[def.name] = def
	f.defs = append(f.defs, def)
}

// MarkFlagRequired 标记必填选项。
func (f *FlagSet) MarkFlagRequired(name string) error {
	def := f.byName[name]
	if def == nil {
		return fmt.Errorf("cli: unknown flag %s", name)
	}
	def.required = true
	return nil
}

func (f *FlagSet) parse(args []string) ([]string, bool, error) {
	if f == nil {
		f = newFlagSet()
	}
	var positionals []string
	help := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positionals = append(positionals, args[i+1:]...)
			break
		}
		if arg == "-h" || arg == "--help" {
			help = true
			continue
		}
		if !strings.HasPrefix(arg, "--") {
			positionals = append(positionals, arg)
			continue
		}
		name, value, hasValue := strings.Cut(strings.TrimPrefix(arg, "--"), "=")
		def := f.byName[name]
		if def == nil {
			return nil, false, fmt.Errorf("未知参数 --%s", name)
		}
		if !hasValue {
			i++
			if i >= len(args) {
				return nil, false, fmt.Errorf("参数 --%s 缺少值", name)
			}
			value = args[i]
		}
		if err := def.setValue(value); err != nil {
			return nil, false, err
		}
	}
	for _, def := range f.defs {
		if def.required && !def.set {
			return nil, false, fmt.Errorf("缺少必填参数 --%s", def.name)
		}
	}
	return positionals, help, nil
}

func (d *flagDef) setValue(value string) error {
	switch d.kind {
	case "string":
		*d.target.(*string) = value
	case "uint64":
		parsed, err := strconv.ParseUint(value, 10, 64)
		if err != nil {
			return fmt.Errorf("参数 --%s 需要 uint64: %w", d.name, err)
		}
		*d.target.(*uint64) = parsed
	default:
		return errors.New("cli: unsupported flag kind")
	}
	d.set = true
	return nil
}
