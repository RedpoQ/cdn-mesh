package config

import (
	"path/filepath"
	"testing"
)

func TestTemplateSourcesAreValidated(t *testing.T) {
	base := func() ControllerConfig {
		cfg, err := LoadController(filepath.Join("..", "..", "config.example.json"))
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	ok := base()
	ok.TemplateSources = map[string]TemplateSource{"sj": {URL: "https://panel.example.com/sub"}}
	if err := ok.Validate(); err != nil {
		t.Fatalf("a valid source was rejected: %v", err)
	}
	unknown := base()
	unknown.TemplateSources = map[string]TemplateSource{"nope": {URL: "https://panel.example.com/sub"}}
	if err := unknown.Validate(); err == nil {
		t.Fatal("a source for an undeclared VPS must be rejected")
	}
	empty := base()
	empty.TemplateSources = map[string]TemplateSource{"sj": {}}
	if err := empty.Validate(); err == nil {
		t.Fatal("a source without url or file must be rejected")
	}
	both := base()
	both.TemplateSources = map[string]TemplateSource{"sj": {URL: "https://panel.example.com/sub", File: "/tmp/x"}}
	if err := both.Validate(); err == nil {
		t.Fatal("a source with both url and file must be rejected")
	}
	fast := base()
	fast.TemplateSources = map[string]TemplateSource{"sj": {URL: "https://panel.example.com/sub", RefreshSeconds: 30}}
	if err := fast.Validate(); err == nil {
		t.Fatal("a refresh faster than five minutes must be rejected")
	}
}
