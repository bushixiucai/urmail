//go:build !wasip1

package plugingo

import "crypto/rand"

// 非 wasip1 构建（宿主侧工具与单元测试）没有 host_call：传输返回 ErrHostCallUnsupported。
func init() {
	hostCallTransport = func([]byte) ([]byte, error) { return nil, ErrHostCallUnsupported }
	hostRandomSource = func(n int) []byte {
		b := make([]byte, n)
		if _, err := rand.Read(b); err != nil {
			return nil
		}
		return b
	}
}
