package backups

import "syscall"

func freeBytes(dir string) *int64 {
	var st syscall.Statfs_t
	if dir == "" || syscall.Statfs(dir, &st) != nil {
		return nil
	}
	n := int64(st.Bavail) * int64(st.Bsize)
	return &n
}
