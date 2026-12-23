package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"go.mau.fi/whatsmeow"
)

// fakeWhatsApp hands out the files it holds, by link, without any network, and remembers what it was asked for.
type fakeWhatsApp struct {
	files map[string]string
	asked []string
}

func (fake *fakeWhatsApp) Download(_ context.Context, msg whatsmeow.DownloadableMessage) ([]byte, error) {
	path := msg.GetDirectPath()
	fake.asked = append(fake.asked, path)
	content, exists := fake.files[path]
	if !exists {
		return nil, fmt.Errorf("no file at %s", path)
	}
	return []byte(content), nil
}

// receiveFile stores a message with a file, whose content is made up from its ID.
func (fake *fakeWhatsApp) receiveFile(t *testing.T, messageStore *MessageStore, id, mediaType, filename string) (content string) {
	t.Helper()
	content = "content of " + id
	link := fmt.Sprintf("/%x", id)
	if fake.files == nil {
		fake.files = map[string]string{}
	}
	fake.files[link] = content
	hash := sha256.Sum256([]byte(content))
	err := messageStore.StoreMessage(id, testChat.String(), testSender.User, "", testSentAt, false, mediaType, filename,
		"https://example.net"+link, []byte("key"), hash[:], []byte("encrypted hash"), uint64(len(content)))
	if err != nil {
		t.Fatalf("cannot store the message: %v", err)
	}
	return content
}

func (fake *fakeWhatsApp) expectDownload(t *testing.T, messageStore *MessageStore, id, content string) (path string) {
	t.Helper()
	success, _, _, path, err := downloadMedia(fake, messageStore, id, testChat.String())
	if err != nil || !success {
		t.Fatalf("cannot download %s: %v", id, err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("cannot read %s: %v", id, err)
	}
	if string(got) != content {
		t.Errorf("asked for %s and got %q, want %q", id, got, content)
	}
	return path
}

func chatFolder(t *testing.T) string {
	t.Helper()
	folder, err := filepath.Abs(filepath.Join("store", testChat.String()))
	if err != nil {
		t.Fatal(err)
	}
	return folder
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestMessagesThatShareAFileNameKeepTheirOwnFile(t *testing.T) {
	for mediaType, sharedName := range map[string]string{
		"image":    "image_20260115_103000.jpg", // two photos received in the same second
		"document": "guia.pdf",                  // two files the sender called the same
	} {
		t.Run(mediaType, func(t *testing.T) {
			messageStore, fake := newTestStore(t), &fakeWhatsApp{}
			first := fake.receiveFile(t, messageStore, "MSG1", mediaType, sharedName)
			second := fake.receiveFile(t, messageStore, "MSG2", mediaType, sharedName)
			fake.expectDownload(t, messageStore, "MSG1", first)
			fake.expectDownload(t, messageStore, "MSG2", second)
			fake.expectDownload(t, messageStore, "MSG1", first)
			if len(fake.asked) != 2 {
				t.Errorf("downloaded %d times, want once per message", len(fake.asked))
			}
		})
	}
}

// Files used to be saved with the name alone, without the message ID.
func TestAFileDownloadedBeforeIsNotLost(t *testing.T) {
	const sharedName = "image_20260115_103000.jpg"
	messageStore, fake := newTestStore(t), &fakeWhatsApp{}
	first := fake.receiveFile(t, messageStore, "MSG1", "image", sharedName)
	second := fake.receiveFile(t, messageStore, "MSG2", "image", sharedName)
	before := filepath.Join(chatFolder(t), sharedName)
	writeFile(t, before, first)

	if path := fake.expectDownload(t, messageStore, "MSG1", first); path != before {
		t.Errorf("found at %s, want %s", path, before)
	}
	if len(fake.asked) != 0 {
		t.Errorf("downloaded again a file that was already there")
	}
	fake.expectDownload(t, messageStore, "MSG2", second)
	fake.expectDownload(t, messageStore, "MSG1", first)
}

func TestAFileCutHalfwayIsDownloadedAgain(t *testing.T) {
	messageStore, fake := newTestStore(t), &fakeWhatsApp{}
	content := fake.receiveFile(t, messageStore, "MSG1", "image", "foto.jpg")
	path := fake.expectDownload(t, messageStore, "MSG1", content)
	writeFile(t, path, content[:3])
	fake.expectDownload(t, messageStore, "MSG1", content)
}

// The sender chooses both the file name and the message ID.
func TestADownloadStaysInTheFolderOfItsChat(t *testing.T) {
	for name, sent := range map[string]struct{ id, filename string }{
		"file name": {"MSG1", "../../ajeno.txt"},
		"absolute":  {"MSG1", "/ajeno.txt"},
		"parent":    {"MSG1", ".."},
		"ID":        {"../../ajeno", "guia.txt"},
	} {
		t.Run(name, func(t *testing.T) {
			messageStore, fake := newTestStore(t), &fakeWhatsApp{}
			content := fake.receiveFile(t, messageStore, sent.id, "document", sent.filename)
			writeFile(t, "ajeno.txt", content) // even the same content is not taken from outside
			path := fake.expectDownload(t, messageStore, sent.id, content)
			if folder := filepath.Dir(path); folder != chatFolder(t) {
				t.Errorf("found in %s, want %s", folder, chatFolder(t))
			}
		})
	}
}

func TestALongFileNameIsCutWithoutBreakingIt(t *testing.T) {
	longest := strings.Repeat("ñ", 125) + "1.pdf" // 255 bytes, the most a file name can have
	messageStore, fake := newTestStore(t), &fakeWhatsApp{}
	content := fake.receiveFile(t, messageStore, "MSG1", "document", longest)
	path := fake.expectDownload(t, messageStore, "MSG1", content)
	if filepath.Ext(path) != ".pdf" || !utf8.ValidString(path) {
		t.Errorf("saved as %q, want readable text and a .pdf", filepath.Base(path))
	}
}
