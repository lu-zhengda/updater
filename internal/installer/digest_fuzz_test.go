package installer

import (
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"testing"
)

func FuzzDownloadDigest(f *testing.F) {
	f.Add([]byte("download"), uint16(3))
	f.Add([]byte{}, uint16(0))
	f.Add([]byte{0, 255, 128}, uint16(65535))
	f.Fuzz(func(t *testing.T, data []byte, split uint16) {
		if len(data) > 65536 {
			t.Skip()
		}
		a, b := sha256.Sum256(data), sha512.Sum512(data)
		n := int(split) % (len(data) + 1)
		for _, want := range []string{"sha256:" + hex.EncodeToString(a[:]), "sha512:" + base64.StdEncoding.EncodeToString(b[:])} {
			h, err := digestHasher(want)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = h.Write(data[:n])
			_, _ = h.Write(data[n:])
			if err := verifyDigest(want, h); err != nil {
				t.Fatal(err)
			}
			_, _ = h.Write([]byte{0})
			if verifyDigest(want, h) == nil {
				t.Fatal("accepted changed payload")
			}
		}
	})
}
