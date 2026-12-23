package main

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestTemplateLockPath(t *testing.T) {
	configDir := func() (string, error) { return filepath.Join("home", "config"), nil }
	got, err := templateLockPath("", configDir)
	if want := filepath.Join("home", "config", "adf", "template.lock"); err != nil || got != want {
		t.Errorf("without SMOLVM_DATA_DIR: got %q, %v; want %q", got, err, want)
	}

	got, err = templateLockPath(filepath.Join("data", "smolvm"), configDir)
	if want := filepath.Join("data", "smolvm", ".adf", "template.lock"); err != nil || got != want {
		t.Errorf("with SMOLVM_DATA_DIR: got %q, %v; want %q", got, err, want)
	}

	noConfig := errors.New("no config directory")
	if _, err := templateLockPath("", func() (string, error) { return "", noConfig }); !errors.Is(err, noConfig) {
		t.Errorf("without a config directory: got %v, want %v", err, noConfig)
	}
}
