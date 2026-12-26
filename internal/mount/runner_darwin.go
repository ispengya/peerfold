package mount

func platformMountArgs() []string {
	return []string{"-o", "volname=" + defaultVolumeName}
}
