package app

func fileOwner(string) (uid, gid int, ok bool) { return 0, 0, false }

func chownTree(string, int, int, ...string) error { return nil }
