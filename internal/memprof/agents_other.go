//go:build !windows

package memprof

type noSystem struct{}

func newProcSystem() procSystem { return noSystem{} }

func (noSystem) List() ([]procEntry, error)      { return nil, ErrUnsupported }
func (noSystem) Open(uint32) (procHandle, error) { return nil, ErrUnsupported }
