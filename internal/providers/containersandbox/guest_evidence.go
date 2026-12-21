// Guest evidence is read out of a created container before any prompt: the
// engine's copy stream is a tar archive, so its envelope is not the file. This
// file extracts the one regular file the archive carries and hashes its content
// as it streams - nothing is buffered, no content reaches any channel, and no
// tooling is needed inside the guest.
package containersandbox

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path"
	"strings"
	"time"

	"github.com/Josepavese/matrix/internal/logic/childenv"
)

const (
	// maxGuestEvidenceBytes bounds the content one evidence read will hash.
	// The read streams, so memory stays constant; the bound is the time and I/O
	// a launch spends proving one identity.
	maxGuestEvidenceBytes = 1 << 30
	// guestEvidenceTimeout bounds one evidence read. A launcher is copied out
	// of the daemon, which is slower than an inspect call.
	guestEvidenceTimeout = 60 * time.Second
)

var (
	errGuestArchiveUnreadable = errors.New("the guest copy stream is not a readable archive")
	errGuestEvidenceTooLarge  = errors.New("the guest file exceeds the evidence bound")
)

// guestArchive is what a container copy stream carried: how many entries it
// held, how many of them were regular files, the name of the first regular
// file and the SHA-256 of that file's content.
type guestArchive struct {
	entries int
	regular int
	name    string
	digest  string
}

// guestFileDigest returns the SHA-256 of the content of one file inside a
// created container. An absent path, a path that is not a regular file and an
// archive carrying anything other than that one file all refuse, each with its
// own named reason.
func guestFileDigest(ctx context.Context, engine, name, guestPath string) (string, error) {
	base := path.Base(guestPath)
	ctx, cancel := context.WithTimeout(ctx, guestEvidenceTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, engine, "cp", name+":"+guestPath, "-")
	cmd.Env = childenv.Environment()
	cmd.WaitDelay = time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", fmt.Errorf("sandbox guest evidence unavailable for %s", base)
	}
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("sandbox guest evidence absent for %s", base)
	}

	archive, readErr := scanGuestArchive(stdout, maxGuestEvidenceBytes)
	// The engine must be allowed to finish writing before it is waited for.
	_, _ = io.Copy(io.Discard, stdout)
	waitErr := cmd.Wait()

	switch {
	case errors.Is(readErr, errGuestEvidenceTooLarge):
		return "", fmt.Errorf("sandbox guest evidence exceeds the %d byte bound for %s", maxGuestEvidenceBytes, base)
	case readErr != nil, waitErr != nil && archive.entries > 0:
		return "", fmt.Errorf("sandbox guest evidence cannot be verified for %s", base)
	case archive.entries == 0:
		return "", fmt.Errorf("sandbox guest evidence absent for %s", base)
	}
	if err := guestArchiveVerdict(archive, guestPath); err != nil {
		return "", err
	}
	return archive.digest, nil
}

// guestArchiveVerdict refuses every stream that is not exactly the requested
// regular file: a directory, a symlink, a link, a second file or an entry
// named for something else than the requested path.
func guestArchiveVerdict(archive guestArchive, guestPath string) error {
	base := path.Base(guestPath)
	if archive.entries != 1 || archive.regular != 1 {
		return fmt.Errorf("sandbox guest evidence refused for %s: the guest path is not a regular file", base)
	}
	if !guestEntryIsPath(archive.name, guestPath) {
		return fmt.Errorf("sandbox guest evidence refused for %s: the copy stream does not carry that path", base)
	}
	return nil
}

// scanGuestArchive walks a container copy stream and hashes the content of its
// first regular entry. Archive metadata headers are not entries; every other
// entry is counted, so a stream carrying a directory, a symlink, a link or a
// second file is refused by the caller rather than silently reduced to one
// file's digest.
func scanGuestArchive(stream io.Reader, limit int64) (guestArchive, error) {
	var archive guestArchive
	reader := tar.NewReader(stream)
	hasher := sha256.New()
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return archive, nil
		}
		if err != nil {
			return archive, errGuestArchiveUnreadable
		}
		if header.Typeflag == tar.TypeXHeader || header.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		archive.entries++
		// The reader already normalizes the legacy regular type and the
		// trailing-slash directory form, so a regular file is TypeReg here.
		if header.Typeflag != tar.TypeReg {
			continue
		}
		archive.regular++
		if archive.regular > 1 {
			continue
		}
		archive.name = header.Name
		written, err := io.Copy(hasher, io.LimitReader(reader, limit+1))
		if err != nil {
			return archive, errGuestArchiveUnreadable
		}
		if written > limit {
			return archive, errGuestEvidenceTooLarge
		}
		archive.digest = hex.EncodeToString(hasher.Sum(nil))
	}
}

// guestEntryIsPath reports whether an archive entry names the requested guest
// path. Engines name a copied file either by its base name or by its path
// inside the container; a prefixed name belongs to a copy of a directory and
// is refused.
func guestEntryIsPath(entry, guestPath string) bool {
	want := path.Clean("/" + guestPath)
	got := strings.TrimPrefix(path.Clean("/"+entry), "/")
	return got == path.Base(want) || got == strings.TrimPrefix(want, "/")
}
