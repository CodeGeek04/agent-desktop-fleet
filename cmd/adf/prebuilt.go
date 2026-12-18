package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/CodeGeek04/agent-desktop-fleet/internal/image"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/prebuilt"
)

// prebuiltImage picks where a new template's image comes from. By default it is the release
// asset for the catalog entry's image version and this CPU, downloaded once into the user
// cache. ADF_IMAGE (the default entry) and ADF_IMAGE_<NAME> (other entries, such as
// ADF_IMAGE_UBUNTU) override it: "build" builds from the entry's base image, an http(s) URL
// downloads that file, and anything else is used as a local image file.
func prebuiltImage() func(context.Context, image.OS, func(string)) (string, error) {
	cache, cacheErr := os.UserCacheDir()
	return func(ctx context.Context, o image.OS, progress func(string)) (string, error) {
		override := os.Getenv(imageEnv(o.Name))
		isURL := strings.HasPrefix(override, "http://") || strings.HasPrefix(override, "https://")
		switch {
		case override == "build":
			return "", nil
		case override != "" && !isURL:
			return override, nil
		}
		url := prebuilt.URL(o.Name, o.Version, runtime.GOARCH)
		if override != "" {
			url = override
		}
		if cacheErr != nil {
			return "", cacheErr
		}
		f := &prebuilt.Fetcher{CacheDir: filepath.Join(cache, "adf", "images")}
		return f.Get(ctx, url, progress)
	}
}

// imageEnv is the variable that overrides a catalog entry's image.
func imageEnv(osName string) string {
	if osName == image.Default {
		return "ADF_IMAGE"
	}
	return "ADF_IMAGE_" + strings.ToUpper(osName)
}
