package sandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/opencontainers/go-digest"
	"github.com/opencontainers/image-spec/specs-go"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content/memory"
)

type ociTestImage struct {
	artifactType string
	arch         string
	// レイヤーのみ差し替え, image.jsonのダイジェストは元の値
	tamper string
}

func pushBlob(t *testing.T, store *memory.Store, mediaType string, data []byte, annotations map[string]string) ocispec.Descriptor {
	t.Helper()
	desc := ocispec.Descriptor{MediaType: mediaType, Digest: digest.FromBytes(data), Size: int64(len(data)), Annotations: annotations}
	if err := store.Push(context.Background(), desc, bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	return desc
}

func pushOCIImage(t *testing.T, dir string, o ociTestImage) *ociSource {
	t.Helper()
	ctx := context.Background()
	store := memory.New()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var layers []ocispec.Descriptor
	for _, ent := range entries {
		data, err := os.ReadFile(filepath.Join(dir, ent.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if ent.Name() == o.tamper {
			data = append(data, '!')
		}
		layers = append(layers, pushBlob(t, store, "application/octet-stream", data, map[string]string{ocispec.AnnotationTitle: ent.Name()}))
	}
	man, err := oras.PackManifest(ctx, store, oras.PackManifestVersion1_1, o.artifactType, oras.PackManifestOptions{Layers: layers})
	if err != nil {
		t.Fatal(err)
	}
	man.Platform = &ocispec.Platform{OS: "linux", Architecture: o.arch}
	idx, err := json.Marshal(ocispec.Index{Versioned: specs.Versioned{SchemaVersion: 2}, MediaType: ocispec.MediaTypeImageIndex, Manifests: []ocispec.Descriptor{man}})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Tag(ctx, pushBlob(t, store, ocispec.MediaTypeImageIndex, idx, nil), "1.0.0"); err != nil {
		t.Fatal(err)
	}
	return &ociSource{target: store, name: "example.com/sandbox-image", ref: "1.0.0"}
}

func TestRegisterImageFromOCI(t *testing.T) {
	ctx := context.Background()
	dir := fakeImage(t, "v1.0.0")
	m := newGenManager(t)
	src := pushOCIImage(t, dir, ociTestImage{artifactType: ImageArtifactType, arch: runtime.GOARCH})
	gen, err := m.register(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(gen.info.Source, "example.com/sandbox-image:1.0.0@sha256:") || gen.info.FirecrackerVersion != "v1.0.0" {
		t.Errorf("info = %+v", gen.info)
	}
	// ローカルのディレクトリと同じマニフェストは同じ世代
	local, err := newGenManager(t).register(ctx, dirSource(dir))
	if err != nil {
		t.Fatal(err)
	}
	if local.info.ID != gen.info.ID {
		t.Errorf("id %s differs from local %s", gen.info.ID, local.info.ID)
	}
	kernel, err := os.ReadFile(filepath.Join(gen.dir, "kernel"))
	if err != nil || string(kernel) != "kernel v1.0.0" {
		t.Errorf("kernel = %q, %v", kernel, err)
	}

	other := "arm64"
	if runtime.GOARCH == other {
		other = "amd64"
	}
	cases := map[string]ociTestImage{
		"other platform":      {artifactType: ImageArtifactType, arch: other},
		"other artifact type": {artifactType: "application/vnd.example", arch: runtime.GOARCH},
		"tampered layer":      {artifactType: ImageArtifactType, arch: runtime.GOARCH, tamper: "kernel"},
	}
	for name, o := range cases {
		m := newGenManager(t)
		if _, err := m.register(ctx, pushOCIImage(t, dir, o)); err == nil {
			t.Errorf("%s: expected error", name)
		}
		if entries, _ := os.ReadDir(m.imagesDir()); len(entries) != 0 {
			t.Errorf("%s: partial generation kept", name)
		}
	}
}

func TestOpenImageSource(t *testing.T) {
	cases := map[string]string{
		"/var/lib/sandbox-image":                       "/var/lib/sandbox-image",
		"ghcr.io/chan-mai/sandbox-image:1.0.0":         "ghcr.io/chan-mai/sandbox-image:1.0.0",
		"ghcr.io/chan-mai/sandbox-image@" + testDigest: "ghcr.io/chan-mai/sandbox-image@" + testDigest,
	}
	for in, want := range cases {
		src, err := openImageSource(in)
		if err != nil || src.String() != want {
			t.Errorf("%s: %v, %v", in, src, err)
		}
	}
	if src, err := openImageSource("./image"); err != nil || !filepath.IsAbs(src.String()) {
		t.Errorf("relative path: %v, %v", src, err)
	}
	for _, in := range []string{"ghcr.io/chan-mai/sandbox-image", "not a reference"} {
		if _, err := openImageSource(in); err == nil {
			t.Errorf("%s: expected error", in)
		}
	}
}
