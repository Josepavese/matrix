package containersandbox

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
)

const guestEvidencePayload = "the approved launcher bytes\n"

// guestEvidenceStream builds a container copy stream: the tar archive an
// engine writes to stdout for a copied path.
func guestEvidenceStream(t *testing.T, headers ...*tar.Header) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := tar.NewWriter(&buffer)
	for _, header := range headers {
		// legacyRegular is the pre-1.1 regular-file type byte, which the
		// reader normalizes; the fixture writes it without naming the
		// deprecated constant.
		const legacyRegular = '\x00'
		if header.Size == 0 && (header.Typeflag == tar.TypeReg || header.Typeflag == legacyRegular) {
			header.Size = int64(len(guestEvidencePayload))
		}
		if err := writer.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if header.Typeflag == tar.TypeReg || header.Typeflag == legacyRegular {
			if _, err := writer.Write([]byte(guestEvidencePayload)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func regularGuestFile(name string) *tar.Header {
	return &tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o755}
}

func guestEvidenceDigest(t *testing.T, stream []byte, guestPath string) (string, error) {
	t.Helper()
	archive, err := scanGuestArchive(bytes.NewReader(stream), maxGuestEvidenceBytes)
	if err != nil {
		return "", err
	}
	if err := guestArchiveVerdict(archive, guestPath); err != nil {
		return "", err
	}
	return archive.digest, nil
}

// TestGuestEvidenceHashesTheFileNotTheArchiveEnvelope is issue #52's
// mechanism: the engine's copy stream is a tar archive, so hashing the stream
// measures the transport envelope and never matches the approved file.
func TestGuestEvidenceHashesTheFileNotTheArchiveEnvelope(t *testing.T) {
	stream := guestEvidenceStream(t, regularGuestFile("dsh-acp"))
	sum := sha256.Sum256([]byte(guestEvidencePayload))
	want := hex.EncodeToString(sum[:])

	envelope := sha256.Sum256(stream)
	if hex.EncodeToString(envelope[:]) == want {
		t.Fatal("the fixture must not make the envelope and the content coincide")
	}
	digest, err := guestEvidenceDigest(t, stream, "/opt/agent/dsh-acp")
	if err != nil {
		t.Fatalf("an exact copy of the approved file must be admitted: %v", err)
	}
	if digest != want {
		t.Fatalf("the digest must be the file content's, got %s want %s", digest, want)
	}
}

func TestGuestEvidenceAdmitsEitherEntryNaming(t *testing.T) {
	for _, name := range []string{"dsh-acp", "opt/agent/dsh-acp", "./dsh-acp"} {
		digest, err := guestEvidenceDigest(t, guestEvidenceStream(t, regularGuestFile(name)), "/opt/agent/dsh-acp")
		if err != nil {
			t.Fatalf("entry name %q must be admitted: %v", name, err)
		}
		sum := sha256.Sum256([]byte(guestEvidencePayload))
		if digest != hex.EncodeToString(sum[:]) {
			t.Fatalf("entry name %q produced %s", name, digest)
		}
	}
}

func TestGuestEvidenceSkipsArchiveMetadataHeaders(t *testing.T) {
	stream := guestEvidenceStream(t,
		&tar.Header{Name: "pax_global_header", Typeflag: tar.TypeXGlobalHeader},
		regularGuestFile("dsh-acp"),
	)
	if _, err := guestEvidenceDigest(t, stream, "/opt/agent/dsh-acp"); err != nil {
		t.Fatalf("an archive metadata header is not an entry: %v", err)
	}
}

func TestGuestEvidenceRefusesEverythingButOneRegularFile(t *testing.T) {
	cases := []struct {
		name    string
		headers []*tar.Header
		want    string
	}{
		{"symlink", []*tar.Header{{Name: "dsh-acp", Typeflag: tar.TypeSymlink, Linkname: "other"}}, "not a regular file"},
		{"hardlink", []*tar.Header{{Name: "dsh-acp", Typeflag: tar.TypeLink, Linkname: "other"}}, "not a regular file"},
		{"directory", []*tar.Header{{Name: "agent/", Typeflag: tar.TypeDir}}, "not a regular file"},
		{"directory with one file", []*tar.Header{{Name: "agent/", Typeflag: tar.TypeDir}, regularGuestFile("agent/dsh-acp")}, "not a regular file"},
		{"two files", []*tar.Header{regularGuestFile("dsh-acp"), regularGuestFile("other")}, "not a regular file"},
		{"another path", []*tar.Header{regularGuestFile("elsewhere")}, "does not carry that path"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := guestEvidenceDigest(t, guestEvidenceStream(t, testCase.headers...), "/opt/agent/dsh-acp")
			if err == nil || !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("must refuse with %q, got %v", testCase.want, err)
			}
		})
	}
}

func TestGuestEvidenceRefusesAnEmptyStream(t *testing.T) {
	archive, err := scanGuestArchive(bytes.NewReader(nil), maxGuestEvidenceBytes)
	if err != nil {
		t.Fatal(err)
	}
	if archive.entries != 0 {
		t.Fatalf("an empty stream carries no entries, got %d", archive.entries)
	}
	if err := guestArchiveVerdict(archive, "/opt/agent/dsh-acp"); err == nil {
		t.Fatal("an empty stream must not verify")
	}
}

func TestGuestEvidenceRefusesAnUnreadableStream(t *testing.T) {
	if _, err := scanGuestArchive(strings.NewReader("not a tar archive at all"), maxGuestEvidenceBytes); !errors.Is(err, errGuestArchiveUnreadable) {
		t.Fatalf("a stream that is not an archive must be refused, got %v", err)
	}
}

func TestGuestEvidenceRefusesContentBeyondTheBound(t *testing.T) {
	stream := guestEvidenceStream(t, regularGuestFile("dsh-acp"))
	if _, err := scanGuestArchive(bytes.NewReader(stream), int64(len(guestEvidencePayload)-1)); !errors.Is(err, errGuestEvidenceTooLarge) {
		t.Fatalf("content beyond the bound must be refused, got %v", err)
	}
}

// TestGuestEvidenceAdmitsTheLegacyRegularEntry keeps the normalization the
// reader performs visible: an archive written with the legacy regular type
// byte is the same regular file, and its content is what gets hashed.
func TestGuestEvidenceAdmitsTheLegacyRegularEntry(t *testing.T) {
	stream := guestEvidenceStream(t, &tar.Header{Name: "dsh-acp", Typeflag: '\x00', Mode: 0o755})
	digest, err := guestEvidenceDigest(t, stream, "/opt/agent/dsh-acp")
	if err != nil {
		t.Fatalf("a legacy regular entry is a regular file: %v", err)
	}
	sum := sha256.Sum256([]byte(guestEvidencePayload))
	if digest != hex.EncodeToString(sum[:]) {
		t.Fatalf("the legacy entry produced %s", digest)
	}
}
