package sandbox

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/registry/remote"
	"oras.land/oras-go/v2/registry/remote/auth"
	"oras.land/oras-go/v2/registry/remote/credentials"
	"oras.land/oras-go/v2/registry/remote/retry"
)

// レイヤーはファイルごと, 非圧縮
const ImageArtifactType = "application/vnd.chan-mai.sandbox.image.v1"

type imageSource interface {
	manifest(ctx context.Context) ([]byte, error)
	// ダイジェスト検証済みのファイルのみ配置
	fetch(ctx context.Context, name, digest, dst string, mode os.FileMode) error
	String() string
}

func openImageSource(source string) (imageSource, error) {
	if strings.HasPrefix(source, "/") || strings.HasPrefix(source, ".") {
		dir, err := filepath.Abs(source)
		if err != nil {
			return nil, err
		}
		return dirSource(dir), nil
	}
	repo, err := remote.NewRepository(source)
	if err != nil {
		return nil, fmt.Errorf("parse image reference %q: %w", source, err)
	}
	if repo.Reference.Reference == "" {
		return nil, fmt.Errorf("image reference %q has no tag or digest", source)
	}
	client := &auth.Client{Client: retry.DefaultClient, Cache: auth.NewCache()}
	// docker loginの認証情報, 公開リポジトリは不要
	if store, err := credentials.NewStoreFromDocker(credentials.StoreOptions{}); err == nil {
		client.Credential = credentials.Credential(store)
	}
	repo.Client = client
	return &ociSource{target: repo, name: repo.Reference.Registry + "/" + repo.Reference.Repository, ref: repo.Reference.Reference}, nil
}

type dirSource string

func (d dirSource) String() string { return string(d) }

func (d dirSource) manifest(context.Context) ([]byte, error) {
	return os.ReadFile(filepath.Join(string(d), imageFile))
}

func (d dirSource) fetch(_ context.Context, name, digest, dst string, mode os.FileMode) error {
	f, err := os.Open(filepath.Join(string(d), name))
	if err != nil {
		return err
	}
	defer f.Close()
	return writeVerified(f, digest, dst, mode)
}

func writeVerified(r io.Reader, digest, dst string, mode os.FileMode) error {
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, err = io.Copy(out, io.TeeReader(r, h))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if got := "sha256:" + hex.EncodeToString(h.Sum(nil)); err == nil && got != digest {
		err = fmt.Errorf("digest of %s is %s, want %s", filepath.Base(dst), got, digest)
	}
	if err != nil {
		os.Remove(dst)
	}
	return err
}

type ociSource struct {
	target oras.ReadOnlyTarget
	name   string
	ref    string
	desc   ocispec.Descriptor
	layers map[string]ocispec.Descriptor
}

func (s *ociSource) String() string {
	ref := s.name + ":" + s.ref
	if strings.HasPrefix(s.ref, "sha256:") {
		ref = s.name + "@" + s.ref
	}
	if s.desc.Digest != "" && s.desc.Digest.String() != s.ref {
		ref += "@" + s.desc.Digest.String()
	}
	return ref
}

func (s *ociSource) manifest(ctx context.Context) ([]byte, error) {
	desc, err := s.target.Resolve(ctx, s.ref)
	if err != nil {
		return nil, fmt.Errorf("resolve %s: %w", s, err)
	}
	if desc.MediaType == ocispec.MediaTypeImageIndex {
		if desc, err = s.platformManifest(ctx, desc); err != nil {
			return nil, err
		}
	}
	if desc.MediaType != ocispec.MediaTypeImageManifest {
		return nil, fmt.Errorf("%s: unsupported media type %s", s, desc.MediaType)
	}
	data, err := content.FetchAll(ctx, s.target, desc)
	if err != nil {
		return nil, fmt.Errorf("fetch manifest of %s: %w", s, err)
	}
	var man ocispec.Manifest
	if err := json.Unmarshal(data, &man); err != nil {
		return nil, fmt.Errorf("parse manifest of %s: %w", s, err)
	}
	if man.ArtifactType != ImageArtifactType {
		return nil, fmt.Errorf("%s: artifact type %q is not %s", s, man.ArtifactType, ImageArtifactType)
	}
	s.desc = desc
	s.layers = map[string]ocispec.Descriptor{}
	for _, l := range man.Layers {
		if name := l.Annotations[ocispec.AnnotationTitle]; name != "" {
			s.layers[name] = l
		}
	}
	l, ok := s.layers[imageFile]
	if !ok {
		return nil, fmt.Errorf("%s has no %s layer", s, imageFile)
	}
	return content.FetchAll(ctx, s.target, l)
}

func (s *ociSource) platformManifest(ctx context.Context, desc ocispec.Descriptor) (ocispec.Descriptor, error) {
	data, err := content.FetchAll(ctx, s.target, desc)
	if err != nil {
		return desc, fmt.Errorf("fetch index of %s: %w", s, err)
	}
	var idx ocispec.Index
	if err := json.Unmarshal(data, &idx); err != nil {
		return desc, fmt.Errorf("parse index of %s: %w", s, err)
	}
	for _, m := range idx.Manifests {
		if p := m.Platform; p != nil && p.OS == "linux" && p.Architecture == runtime.GOARCH {
			return m, nil
		}
	}
	return desc, fmt.Errorf("%s has no manifest for linux/%s", s, runtime.GOARCH)
}

func (s *ociSource) fetch(ctx context.Context, name, digest, dst string, mode os.FileMode) error {
	l, ok := s.layers[name]
	if !ok {
		return fmt.Errorf("%s has no layer for %s", s, name)
	}
	if l.Digest.String() != digest {
		return fmt.Errorf("%s: layer digest %s of %s differs from the image manifest", s, l.Digest, name)
	}
	rc, err := s.target.Fetch(ctx, l)
	if err != nil {
		return fmt.Errorf("fetch %s from %s: %w", name, s, err)
	}
	defer rc.Close()
	vr := content.NewVerifyReader(rc, l)
	if err := writeVerified(vr, digest, dst, mode); err != nil {
		return err
	}
	if err := vr.Verify(); err != nil {
		os.Remove(dst)
		return fmt.Errorf("verify %s: %w", name, err)
	}
	return nil
}
