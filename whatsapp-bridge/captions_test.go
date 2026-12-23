package main

import (
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
	"google.golang.org/protobuf/proto"
)

// All data here is made up. No test connects to WhatsApp: the client only carries an invented account.
var (
	testChat   = types.NewJID("700000000000000001", types.GroupServer)
	testSender = types.NewJID("000111222333", types.DefaultUserServer)
	testSentAt = time.Date(2026, 1, 15, 10, 30, 0, 0, time.UTC)
)

const (
	testChatName = "Grupo inventado"
	testCaption  = "Llegaron las cajas, faltan dos"
)

func photo(caption string) *waProto.Message {
	return &waProto.Message{ImageMessage: &waProto.ImageMessage{Caption: optional(caption), URL: proto.String("https://example.invalid/foto")}}
}

func video(caption string) *waProto.Message {
	return &waProto.Message{VideoMessage: &waProto.VideoMessage{Caption: optional(caption)}}
}

func document(caption string) *waProto.Message {
	return &waProto.Message{DocumentMessage: &waProto.DocumentMessage{Caption: optional(caption), FileName: proto.String("guia.pdf")}}
}

// WhatsApp wraps a document that has a caption, and everything sent in a chat with disappearing messages.
func documentWithCaption(caption string) *waProto.Message {
	return &waProto.Message{DocumentWithCaptionMessage: &waProto.FutureProofMessage{Message: document(caption)}}
}

func disappearing(msg *waProto.Message) *waProto.Message {
	return &waProto.Message{EphemeralMessage: &waProto.FutureProofMessage{Message: msg}}
}

func optional(text string) *string {
	if text == "" {
		return nil
	}
	return proto.String(text)
}

func offlineClient() *whatsmeow.Client {
	account := types.NewJID("000999888777", types.DefaultUserServer)
	return &whatsmeow.Client{Store: &store.Device{ID: &account}}
}

func newTestStore(t *testing.T) *MessageStore {
	t.Helper()
	t.Chdir(t.TempDir())
	messageStore, err := NewMessageStore()
	if err != nil {
		t.Fatalf("cannot create the store: %v", err)
	}
	t.Cleanup(func() { messageStore.Close() })
	if err := messageStore.StoreChat(testChat.String(), testChatName, testSentAt); err != nil {
		t.Fatalf("cannot store the chat: %v", err)
	}
	return messageStore
}

// receiveLive delivers a message as whatsmeow does for a new one: already unwrapped.
func receiveLive(messageStore *MessageStore, id string, msg *waProto.Message) {
	event := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: testChat, Sender: testSender, IsGroup: true},
			ID:            id,
			Timestamp:     testSentAt,
		},
		RawMessage: msg,
	}
	handleMessage(offlineClient(), messageStore, event.UnwrapRaw(), waLog.Noop)
}

// receiveHistory delivers a message as whatsmeow does for the history: still wrapped.
func receiveHistory(messageStore *MessageStore, id string, msg *waProto.Message) {
	receiveHistoryChat(messageStore, testChat, historyMessage(id, testSentAt, msg))
}

func receiveHistoryChat(messageStore *MessageStore, chat types.JID, messages ...*waHistorySync.HistorySyncMsg) {
	history := &waHistorySync.HistorySync{Conversations: []*waHistorySync.Conversation{{
		ID:       proto.String(chat.String()),
		Name:     proto.String(testChatName),
		Messages: messages,
	}}}
	handleHistorySync(offlineClient(), messageStore, &events.HistorySync{Data: history}, waLog.Noop)
}

func historyMessage(id string, sentAt time.Time, msg *waProto.Message) *waHistorySync.HistorySyncMsg {
	return &waHistorySync.HistorySyncMsg{Message: &waWeb.WebMessageInfo{
		Key:              &waCommon.MessageKey{ID: proto.String(id), Participant: proto.String(testSender.String())},
		MessageTimestamp: proto.Uint64(uint64(sentAt.Unix())),
		Message:          msg,
	}}
}

func storedMessages(t *testing.T, messageStore *MessageStore) []Message {
	t.Helper()
	messages, err := messageStore.GetMessages(testChat.String(), 100)
	if err != nil {
		t.Fatalf("cannot read the messages: %v", err)
	}
	return messages
}

func expectOnly(t *testing.T, messageStore *MessageStore, mediaType, content string) {
	t.Helper()
	messages := storedMessages(t, messageStore)
	if len(messages) != 1 {
		t.Fatalf("stored %d messages, want 1", len(messages))
	}
	if got := messages[0]; got.MediaType != mediaType || got.Content != content {
		t.Errorf("stored [%s] %q, want [%s] %q", got.MediaType, got.Content, mediaType, content)
	}
}

type incomingCase struct {
	name      string
	msg       *waProto.Message
	mediaType string
	content   string
}

func incomingCases() []incomingCase {
	return []incomingCase{
		{"photo with caption", photo(testCaption), "image", testCaption},
		{"video with caption", video(testCaption), "video", testCaption},
		{"document with caption", documentWithCaption(testCaption), "document", testCaption},
		{"photo with caption in a disappearing chat", disappearing(photo(testCaption)), "image", testCaption},
		{"document with caption in a disappearing chat", disappearing(documentWithCaption(testCaption)), "document", testCaption},
		{"photo with caption sent from my own phone", &waProto.Message{DeviceSentMessage: &waProto.DeviceSentMessage{Message: photo(testCaption)}}, "image", testCaption},
		{"photo with caption to view once in a disappearing chat", disappearing(viewOnce(photo(testCaption))), "image", testCaption},
		{"photo without caption", photo(""), "image", ""},
		{"document without caption", document(""), "document", ""},
		{"voice note", &waProto.Message{AudioMessage: &waProto.AudioMessage{}}, "audio", ""},
		{"plain text", &waProto.Message{Conversation: proto.String("hola")}, "", "hola"},
		{"plain text in a disappearing chat", disappearing(&waProto.Message{Conversation: proto.String("hola")}), "", "hola"},
		{"text with a link", &waProto.Message{ExtendedTextMessage: &waProto.ExtendedTextMessage{Text: proto.String("mira esto")}}, "", "mira esto"},
	}
}

func TestNewMessagesKeepTheirText(t *testing.T) {
	for _, tc := range incomingCases() {
		t.Run(tc.name, func(t *testing.T) {
			messageStore := newTestStore(t)
			receiveLive(messageStore, "MSG1", tc.msg)
			expectOnly(t, messageStore, tc.mediaType, tc.content)
		})
	}
}

func TestHistoryKeepsTheText(t *testing.T) {
	for _, tc := range incomingCases() {
		t.Run(tc.name, func(t *testing.T) {
			messageStore := newTestStore(t)
			receiveHistory(messageStore, "MSG1", tc.msg)
			expectOnly(t, messageStore, tc.mediaType, tc.content)
		})
	}
}

func TestMessagesWithoutTextOrMediaAreStillSkipped(t *testing.T) {
	reaction := &waProto.Message{ReactionMessage: &waProto.ReactionMessage{Text: proto.String("ok")}}
	for name, msg := range map[string]*waProto.Message{"reaction": reaction, "empty": {}, "missing": nil} {
		t.Run(name, func(t *testing.T) {
			messageStore := newTestStore(t)
			receiveLive(messageStore, "MSG1", msg)
			receiveHistory(messageStore, "MSG2", msg)
			if messages := storedMessages(t, messageStore); len(messages) != 0 {
				t.Errorf("stored %d messages, want 0", len(messages))
			}
		})
	}
}

// Rows written before captions were stored have an empty content.
func TestHistoryFillsInACaptionMissingFromAnOldRow(t *testing.T) {
	messageStore := newTestStore(t)
	receiveLive(messageStore, "MSG1", photo(""))
	receiveHistory(messageStore, "MSG1", photo(testCaption))
	expectOnly(t, messageStore, "image", testCaption)
}
