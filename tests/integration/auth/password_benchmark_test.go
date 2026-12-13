package auth_tests

import (
	"testing"

	"mobile-backend/internal/security"
)

func BenchmarkLoginPasswordVerify(b *testing.B) {
	const password = "synthetic-benchmark-password"
	encoded, err := security.HashPassword(password)
	if err != nil {
		b.Fatal("cannot prepare password benchmark")
	}
	verify := func(b *testing.B) {
		b.Helper()
		ok, needsRehash, err := security.VerifyPasswordWithRehashCheck(password, encoded)
		if err != nil || !ok || needsRehash {
			b.Error("current password hash failed to verify")
		}
	}
	b.Run("serial", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			verify(b)
		}
	})
	b.Run("parallel", func(b *testing.B) {
		// With -cpu=2 and default parallelism this is two verification workers.
		b.ReportAllocs()
		b.RunParallel(func(worker *testing.PB) {
			for worker.Next() {
				verify(b)
			}
		})
	})
}
