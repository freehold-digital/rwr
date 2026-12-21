package system

// sudoBridge lets a nested sudo ask RWR to authenticate, so the prompt
// is visible. It carries a request and a yes or no, never a password.
type sudoBridge struct{ stop func() }

func (b *sudoBridge) Close() {
	if b != nil {
		b.stop()
	}
}
