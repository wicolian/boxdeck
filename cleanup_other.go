//go:build !linux

package main

import (
	"context"
	"os"
)

// Fail closed on platforms without Linux process identity and mount proofs.
func cleanupAccess(os.FileInfo) int64                           { return 0 }
func sameCleanupDevice(a, b os.FileInfo) bool                   { return false }
func cleanupInode(os.FileInfo) uint64                           { return 0 }
func (cleanupHost) orphans(context.Context) []cleanupItem       { return nil }
func (cleanupHost) orphan(context.Context, string) cleanupItem  { return cleanupItem{} }
func (cleanupHost) terminate(context.Context, cleanupItem) bool { return false }

func cleanupOwned(f os.FileInfo) bool { return false }
