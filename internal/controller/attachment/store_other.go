//go:build !darwin

package attachment

// NewSystemReader returns a reader that reports ErrUnsupported: only macOS
// publishes the evidence automatic checks need.
func NewSystemReader() Reader { return Reader{} }
