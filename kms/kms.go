package kms

import (
	"context"
	"crypto/sha256"
	"fmt"
	"hash"
	"io"

	"github.com/tonymet/gcloud-go/googleapis/auth"
	gkms "github.com/tonymet/gcloud-go/googleapis/kms"
	_ "golang.org/x/crypto/x509roots/fallback"
)

func getClient(ctx context.Context) (*gkms.Client, error) {
	httpClient, err := auth.NewHTTPClient(ctx, gkms.Scope)
	if err != nil {
		return nil, fmt.Errorf("failed to create kms client: %w", err)
	}
	return gkms.NewClient(httpClient), nil
}

// sign a digest instead of the message. Useful when you need to hash
// the digest before signing
func SignAsymmetricDigest(ctx context.Context, w io.Writer, name string, digest hash.Hash) error {
	client, err := getClient(ctx)
	if err != nil {
		return err
	}
	sig, err := client.AsymmetricSignSHA256(ctx, name, digest.Sum(nil))
	if err != nil {
		return fmt.Errorf("failed to sign digest: %w", err)
	}
	n, err := w.Write(sig)
	if n != len(sig) || err != nil {
		return err
	}
	return nil
}

// sign the message using the
// KMS key identified by name
// output signature binary contents into writer
// os.File or bytes.Buffer is recommended for writer. Any io.Writer will do
func SignAsymmetric(w io.Writer, name string, message io.Reader) error {
	ctx := context.Background()
	digest := sha256.New()
	_, err := io.Copy(digest, message)
	if err != nil {
		return fmt.Errorf("failed to create digest: %w", err)
	}
	return SignAsymmetricDigest(ctx, w, name, digest)
}
