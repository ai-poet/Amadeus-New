package main

import (
	"context"
	"errors"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

// --- AppUpdateBackend ---

func (h *ScopeHost) CanInstallPackages() (bool, error) {
	ops, err := h.getOps()
	if err != nil {
		return false, err
	}
	if ops.canInstallPackages == nil {
		return false, nil
	}
	return postAndWait(h, h.timeout, "canInstallPackages timed out", func(ops *scopeOps, done func(bool)) {
		ops.canInstallPackages(done)
	})
}

func (h *ScopeHost) OpenInstallSettings() (bool, error) {
	ops, err := h.getOps()
	if err != nil {
		return false, err
	}
	if ops.openInstallSettings == nil {
		return false, nil
	}
	return postAndWait(h, h.timeout, "openInstallSettings timed out", func(ops *scopeOps, done func(bool)) {
		ops.openInstallSettings(done)
	})
}

func (h *ScopeHost) DownloadAndInstallAPK(ctx context.Context, candidateID string, progress func(host.AppUpdateProgress)) error {
	if updaterTargetOS() != "android" {
		return errUpdatePolicy
	}
	r, err := h.AppUpdateInstall(host.AppUpdateInstallRequest{CandidateID: candidateID, Context: ctx}, progress)
	if err != nil {
		return err
	}
	if !r.OK || r.Mode != "install" {
		return errors.New("安装未交接")
	}
	return nil
}
