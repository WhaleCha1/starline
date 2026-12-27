package coreinstall

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
)

// VerifyBinary checks the managed executable itself, including after copying
// from the user data directory into protected service staging.
func VerifyBinary(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != binaryBytes {
		return errors.New("managed kernel has an unexpected file size or type")
	}
	digest := sha256.New()
	n, err := io.Copy(digest, io.LimitReader(f, binaryBytes+1))
	if err != nil {
		return err
	}
	if n != binaryBytes || hex.EncodeToString(digest.Sum(nil)) != BinarySHA256 {
		return errors.New("managed kernel SHA-256 mismatch")
	}
	return nil
}
