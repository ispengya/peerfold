package main

import (
	"github.com/ispengya/peerfold/internal/config"
	"github.com/ispengya/peerfold/internal/mount"
	"github.com/ispengya/peerfold/internal/pathguard"
)

// Validate the entire proposed set before creating folders or saving any role.
// The caller repeats this under the boundary lock when publishing settings.
func validateRolePaths(list []role) error {
	for _, r := range list {
		if r.kind == "client" {
			if err := pathguard.Shares(r.cfg.Shares); err != nil {
				return err
			}
		}
		if r.kind == "mount" {
			point := r.cfg.MountPoint
			if point == "" {
				var err error
				point, err = mount.DefaultMountPoint()
				if err != nil {
					return err
				}
			}
			if _, err := mount.ValidateMountPoint(point); err != nil {
				return err
			}
			if err := pathguard.OtherMounts(point, r.id()); err != nil {
				return err
			}
			for _, other := range list {
				if other.kind != "client" {
					continue
				}
				for _, share := range other.cfg.Shares {
					if err := pathguard.Pair(share, point); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

func saveClientConfig(path string, cfg config.Config) error {
	return pathguard.WithLock(func() error {
		if err := pathguard.Shares(cfg.Shares); err != nil {
			return err
		}
		return config.Save(path, cfg)
	})
}

// The interactive mount command starts this volume immediately after saving.
func saveMountConfig(path string, cfg config.Config) error {
	return pathguard.WithLock(func() error {
		canonical, err := mount.MountPointForStart(cfg.MountPoint)
		if err != nil {
			return err
		}
		cfg.MountPoint = canonical
		return config.Save(path, cfg)
	})
}
