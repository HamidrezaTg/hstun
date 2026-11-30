//go:build !unix

package exit

func fdStreamCap() int { return 0 }
