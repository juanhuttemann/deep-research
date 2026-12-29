//go:build !unix && !windows

package web

func addrInUse(error) bool { return false }
