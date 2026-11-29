//go:build !windows

package desktop

import "errors"

type noStore struct{}

func sysStore() proxyStore { return noStore{} }

func (noStore) read() (proxyValues, error) { return proxyValues{}, errNoSysProxy }
func (noStore) write(proxyValues) error    { return errNoSysProxy }
func (noStore) refresh()                   {}

var errNoSysProxy = errors.New("the system proxy setting is only on Windows")
