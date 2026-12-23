package main

import (
	"bytes"
	"testing"
	"time"

	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"google.golang.org/protobuf/proto"
)

const testMessageID = "MSG1"

func downloadablePhoto(caption, version string) *waProto.Message {
	return &waProto.Message{ImageMessage: &waProto.ImageMessage{
		Caption:       optional(caption),
		URL:           proto.String("https://example.invalid/" + version),
		MediaKey:      []byte("key " + version),
		FileSHA256:    []byte("sha " + version),
		FileEncSHA256: []byte("enc " + version),
		FileLength:    proto.Uint64(uint64(len(version))),
	}}
}

func viewOnce(msg *waProto.Message) *waProto.Message {
	return &waProto.Message{ViewOnceMessageV2: &waProto.FutureProofMessage{Message: msg}}
}

func expectDownloadable(t *testing.T, messageStore *MessageStore, version string) {
	t.Helper()
	_, _, url, key, sha, enc, length, err := messageStore.GetMediaInfo(testMessageID, testChat.String())
	if err != nil {
		t.Fatalf("cannot read the media info: %v", err)
	}
	complete := url == "https://example.invalid/"+version && bytes.Equal(key, []byte("key "+version)) &&
		bytes.Equal(sha, []byte("sha "+version)) && bytes.Equal(enc, []byte("enc "+version)) && length == uint64(len(version))
	if !complete {
		t.Errorf("stored url=%q key=%q sha=%q enc=%q length=%d, want those of %q", url, key, sha, enc, length, version)
	}
}

func TestAnEmptierResendErasesNothing(t *testing.T) {
	emptied := &waProto.Message{ImageMessage: &waProto.ImageMessage{}}
	for name, wrap := range map[string]func(*waProto.Message) *waProto.Message{
		"plain":        func(msg *waProto.Message) *waProto.Message { return msg },
		"disappearing": disappearing,
		"view once":    viewOnce,
	} {
		t.Run(name, func(t *testing.T) {
			messageStore := newTestStore(t)
			receiveLive(messageStore, testMessageID, wrap(downloadablePhoto(testCaption, "first")))
			receiveHistory(messageStore, testMessageID, wrap(emptied))
			expectOnly(t, messageStore, "image", testCaption)
			expectDownloadable(t, messageStore, "first")
		})
	}
}

// A resend can also be only half empty: each piece that is missing keeps the stored one.
func TestAPartialResendErasesNothing(t *testing.T) {
	for name, missing := range map[string]func(*waProto.ImageMessage){
		"link":           func(img *waProto.ImageMessage) { img.URL = nil },
		"key":            func(img *waProto.ImageMessage) { img.MediaKey = nil },
		"hash":           func(img *waProto.ImageMessage) { img.FileSHA256 = nil },
		"encrypted hash": func(img *waProto.ImageMessage) { img.FileEncSHA256 = nil },
		"length":         func(img *waProto.ImageMessage) { img.FileLength = nil },
		"all, but present": func(img *waProto.ImageMessage) {
			img.URL, img.FileLength = proto.String(""), proto.Uint64(0)
			img.MediaKey, img.FileSHA256, img.FileEncSHA256 = []byte{}, []byte{}, []byte{}
		},
	} {
		t.Run("without "+name, func(t *testing.T) {
			messageStore := newTestStore(t)
			receiveLive(messageStore, testMessageID, downloadablePhoto(testCaption, "first"))
			partial := downloadablePhoto(testCaption, "first")
			missing(partial.ImageMessage)
			receiveHistory(messageStore, testMessageID, partial)
			expectDownloadable(t, messageStore, "first")
		})
	}
}

func TestAResendWithoutTheFileKeepsIt(t *testing.T) {
	text := &waProto.Message{Conversation: proto.String(testCaption)}
	for name, versions := range map[string][2]*waProto.Message{
		"file, then only text": {downloadablePhoto("", "first"), text},
		"only text, then file": {text, downloadablePhoto("", "first")},
	} {
		t.Run(name, func(t *testing.T) {
			messageStore := newTestStore(t)
			receiveLive(messageStore, testMessageID, versions[0])
			receiveHistory(messageStore, testMessageID, versions[1])
			expectOnly(t, messageStore, "image", testCaption)
			expectDownloadable(t, messageStore, "first")
			if storedMessages(t, messageStore)[0].Filename == "" {
				t.Errorf("the file has no name")
			}
		})
	}
}

func TestAResendUpdatesWhoAndWhen(t *testing.T) {
	messageStore := newTestStore(t)
	store := func(sender string, sentAt time.Time, isFromMe bool) {
		if err := messageStore.StoreMessage(testMessageID, testChat.String(), sender, "hola", sentAt, isFromMe, "", "", "", nil, nil, nil, 0); err != nil {
			t.Fatalf("cannot store the message: %v", err)
		}
	}
	store("unknown", testSentAt.Add(-time.Hour), false)
	store(testSender.User, testSentAt, true)
	if got := storedMessages(t, messageStore)[0]; got.Sender != testSender.User || !got.Time.Equal(testSentAt) || !got.IsFromMe {
		t.Errorf("stored %q at %s, from me: %t; want the second version", got.Sender, got.Time, got.IsFromMe)
	}
}

func TestDeletingOrEditingAMessageKeepsTheFirstVersion(t *testing.T) {
	about := func(kind waProto.ProtocolMessage_Type, edited *waProto.Message) *waProto.Message {
		return &waProto.Message{ProtocolMessage: &waProto.ProtocolMessage{
			Type: kind.Enum(), Key: &waCommon.MessageKey{ID: proto.String(testMessageID)}, EditedMessage: edited,
		}}
	}
	for name, change := range map[string]*waProto.Message{
		"deleted for everyone": about(waProto.ProtocolMessage_REVOKE, nil),
		"edited":               about(waProto.ProtocolMessage_MESSAGE_EDIT, downloadablePhoto("otro texto", "second")),
	} {
		t.Run(name, func(t *testing.T) {
			messageStore := newTestStore(t)
			receiveLive(messageStore, testMessageID, downloadablePhoto(testCaption, "first"))
			receiveLive(messageStore, "MSG2", change)
			receiveHistory(messageStore, testMessageID, change)
			expectOnly(t, messageStore, "image", testCaption)
			expectDownloadable(t, messageStore, "first")
		})
	}
}

func TestAFullerResendUpdatesTheMessage(t *testing.T) {
	messageStore := newTestStore(t)
	receiveLive(messageStore, testMessageID, downloadablePhoto("primera version", "first"))
	receiveHistory(messageStore, testMessageID, downloadablePhoto(testCaption, "second"))
	expectOnly(t, messageStore, "image", testCaption)
	expectDownloadable(t, messageStore, "second")
}

func TestAResendKeepsTheFileName(t *testing.T) {
	const downloadedAs = "image_20260115_103000.jpg"
	messageStore := newTestStore(t)
	receiveLive(messageStore, testMessageID, downloadablePhoto(testCaption, "first"))
	if _, err := messageStore.db.Exec("UPDATE messages SET filename = ?", downloadedAs); err != nil {
		t.Fatalf("cannot rename the file: %v", err)
	}
	receiveHistory(messageStore, testMessageID, downloadablePhoto(testCaption, "second"))
	if got := storedMessages(t, messageStore)[0].Filename; got != downloadedAs {
		t.Errorf("file name is %q, want %q", got, downloadedAs)
	}
}
