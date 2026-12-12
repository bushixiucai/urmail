//go:build wasip1

package plugingo

//go:wasmimport extism:host/user host_call
func hostCall(reqOffset uint64) uint64

func init() {
	hostCallTransport = func(req []byte) ([]byte, error) {
		reqOffs := allocBytes(req)
		defer func() {
			if reqOffs != 0 {
				extismFree(reqOffs)
			}
		}()
		return readAndFreeBytes(hostCall(reqOffs)), nil
	}
	hostRandomSource = func(n int) []byte { return RandomBytes(uint64(n)) }
}
