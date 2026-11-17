package seal

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	"github.com/aws/aws-sdk-go-v2/service/kms/types"
)

// KMS returns a sealer whose data key is wrapped by an AWS KMS key: the
// file at path holds only the wrapped key, so it (and the database beside
// it) is useless without kms:Decrypt on keyID. The data key is unwrapped
// once at start and kept in memory.
func KMS(ctx context.Context, region, keyID, path string) (Sealer, error) {
	cfg, err := config.LoadDefaultConfig(ctx, config.WithRegion(region))
	if err != nil {
		return nil, err
	}
	c := kms.NewFromConfig(cfg)
	wrapped, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		out, err := c.GenerateDataKey(ctx, &kms.GenerateDataKeyInput{KeyId: aws.String(keyID), KeySpec: types.DataKeySpecAes256})
		if err != nil {
			return nil, fmt.Errorf("kms: generate data key: %w", err)
		}
		if err := os.WriteFile(path, out.CiphertextBlob, 0o600); err != nil {
			return nil, err
		}
		return fromKey(out.Plaintext, "kms", aws.ToString(out.KeyId))
	} else if err != nil {
		return nil, err
	}
	out, err := c.Decrypt(ctx, &kms.DecryptInput{CiphertextBlob: wrapped, KeyId: aws.String(keyID)})
	if err != nil {
		return nil, fmt.Errorf("kms: unwrap the data key: %w", err)
	}
	return fromKey(out.Plaintext, "kms", aws.ToString(out.KeyId))
}
