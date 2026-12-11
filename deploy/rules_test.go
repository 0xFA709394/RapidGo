package deploy_test

import (
	"os"
	"strings"
	"testing"

	"github.com/rapidgo/rapidgo/internal/yaml"
)

type alertRules struct {
	Groups []struct {
		Name  string `yaml:"name"`
		Rules []struct {
			Alert       string            `yaml:"alert"`
			Expr        string            `yaml:"expr"`
			For         string            `yaml:"for"`
			Labels      map[string]string `yaml:"labels"`
			Annotations map[string]string `yaml:"annotations"`
		} `yaml:"rules"`
	} `yaml:"groups"`
}

func TestAlertRulesShape(t *testing.T) {
	data, err := os.ReadFile("alert-rules.yml")
	if err != nil {
		t.Fatal(err)
	}
	var rules alertRules
	if err := yaml.Unmarshal(data, &rules); err != nil {
		t.Fatal(err)
	}
	if len(rules.Groups) == 0 {
		t.Fatal("no alert groups")
	}
	for _, group := range rules.Groups {
		if group.Name == "" {
			t.Fatal("group without name")
		}
		for _, rule := range group.Rules {
			if rule.Alert == "" || rule.Expr == "" {
				t.Fatalf("incomplete rule in %s: %+v", group.Name, rule)
			}
			if !balanced(rule.Expr) {
				t.Fatalf("unbalanced expression in %s: %s", rule.Alert, rule.Expr)
			}
			if rule.Labels["severity"] == "" {
				t.Fatalf("missing severity in %s", rule.Alert)
			}
			if len(rule.Annotations) == 0 {
				t.Fatalf("missing annotations in %s", rule.Alert)
			}
		}
	}
}

func balanced(expr string) bool {
	var parens, brackets int
	for _, ch := range expr {
		switch ch {
		case '(':
			parens++
		case ')':
			parens--
		case '[':
			brackets++
		case ']':
			brackets--
		}
		if parens < 0 || brackets < 0 {
			return false
		}
	}
	return parens == 0 && brackets == 0 && !strings.Contains(expr, "TODO")
}
