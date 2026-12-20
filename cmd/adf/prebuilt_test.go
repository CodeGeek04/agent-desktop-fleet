package main

import (
	"context"
	"testing"

	"github.com/CodeGeek04/agent-desktop-fleet/internal/image"
)

func TestImageEnv(t *testing.T) {
	if got := imageEnv("debian"); got != "ADF_IMAGE" {
		t.Errorf("imageEnv(debian) = %q", got)
	}
	if got := imageEnv("ubuntu"); got != "ADF_IMAGE_UBUNTU" {
		t.Errorf("imageEnv(ubuntu) = %q", got)
	}
}

func TestPrebuiltImageOverrides(t *testing.T) {
	t.Setenv("ADF_IMAGE", "build")
	t.Setenv("ADF_IMAGE_UBUNTU", "/images/ubuntu.tar.gz")
	get := prebuiltImage()
	if path, err := get(context.Background(), image.Debian, nil); err != nil || path != "" {
		t.Fatalf("ADF_IMAGE=build: path %q, err %v; want an empty path (build from the base image)", path, err)
	}
	if path, err := get(context.Background(), image.Ubuntu, nil); err != nil || path != "/images/ubuntu.tar.gz" {
		t.Fatalf("ADF_IMAGE_UBUNTU: path %q, err %v", path, err)
	}
}
