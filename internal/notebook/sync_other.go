//go:build !darwin && !linux && !android

package notebook

func syncDir(string) error {
	return nil
}
