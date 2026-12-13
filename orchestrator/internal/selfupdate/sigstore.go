package selfupdate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/sigstore/sigstore-go/pkg/bundle"
	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/tuf"
	"github.com/sigstore/sigstore-go/pkg/verify"
)

func SigstoreVerifier(cacheDir string) Verifier {
	return func(ctx context.Context, digest []byte, bundles []json.RawMessage) error {
		opts := tuf.DefaultOptions().WithCachePath(cacheDir)
		opts.Context = ctx
		trusted, err := root.FetchTrustedRootWithOptions(opts)
		if err != nil {
			return fmt.Errorf("fetch sigstore trusted root: %w", err)
		}
		v, err := verify.NewVerifier(trusted,
			verify.WithSignedCertificateTimestamps(1),
			verify.WithTransparencyLog(1),
			verify.WithObserverTimestamps(1))
		if err != nil {
			return err
		}
		id, err := verify.NewShortCertificateIdentity(signerIssuer, "", signerIdentity, "")
		if err != nil {
			return err
		}
		return verifyBundles(v, id, digest, bundles)
	}
}

func verifyBundles(v *verify.Verifier, id verify.CertificateIdentity, digest []byte, bundles []json.RawMessage) error {
	policy := verify.NewPolicy(verify.WithArtifactDigest("sha256", digest), verify.WithCertificateIdentity(id))
	var errs []error
	for _, raw := range bundles {
		var b bundle.Bundle
		if err := b.UnmarshalJSON(raw); err != nil {
			errs = append(errs, err)
			continue
		}
		res, err := v.Verify(&b, policy)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if res.Statement == nil || res.Statement.GetPredicateType() != slsaProvenance {
			errs = append(errs, errors.New("attestation is not SLSA provenance"))
			continue
		}
		return nil
	}
	return errors.Join(errs...)
}

const slsaProvenance = "https://slsa.dev/provenance/v1"
