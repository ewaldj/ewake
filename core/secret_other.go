//go:build !darwin && !windows

package core

// No system key store here; ewake-server sets FileSecrets.
type osSecrets struct{ MemorySecrets }
