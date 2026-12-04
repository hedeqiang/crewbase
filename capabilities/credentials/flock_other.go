//go:build !unix

package credentials

func lockFile(string) (func(), error) {
	return func() {}, nil
}
