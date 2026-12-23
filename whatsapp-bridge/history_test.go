package main

import (
	"slices"
	"testing"
	"time"

	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

// A chat the store has never seen: it only exists if the history creates it.
var testNewChat = types.NewJID("700000000000000002", types.GroupServer)

func textAt(id string, sentAt time.Time) *waHistorySync.HistorySyncMsg {
	return historyMessage(id, sentAt, &waProto.Message{Conversation: proto.String("texto de " + id)})
}

func textWithoutTime(id string) *waHistorySync.HistorySyncMsg {
	msg := textAt(id, testSentAt)
	msg.Message.MessageTimestamp = nil
	return msg
}

func storedIDs(t *testing.T, messageStore *MessageStore, chat types.JID) []string {
	t.Helper()
	rows, err := messageStore.db.Query("SELECT id FROM messages WHERE chat_jid = ? ORDER BY id", chat.String())
	if err != nil {
		t.Fatalf("cannot read the messages: %v", err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("cannot read a message: %v", err)
		}
		ids = append(ids, id)
	}
	return ids
}

func chatDates(t *testing.T, messageStore *MessageStore) map[string]time.Time {
	t.Helper()
	chats, err := messageStore.GetChats()
	if err != nil {
		t.Fatalf("cannot read the chats: %v", err)
	}
	return chats
}

func expectChatDate(t *testing.T, messageStore *MessageStore, chat types.JID, want time.Time) {
	t.Helper()
	got, exists := chatDates(t, messageStore)[chat.String()]
	if !exists {
		t.Fatalf("the chat is not stored")
	}
	if !got.Equal(want) {
		t.Errorf("the chat's last message is from %s, want %s", got, want)
	}
}

func TestAHistoryMessageWithoutTimeOnlyLosesItself(t *testing.T) {
	newer, older := textAt("NEWER", testSentAt), textAt("OLDER", testSentAt.Add(-time.Hour))
	zeroTime := textAt("ZERO", time.Unix(0, 0))
	for name, messages := range map[string][]*waHistorySync.HistorySyncMsg{
		"no time, first":      {textWithoutTime("LOST"), newer, older},
		"no time, in between": {newer, textWithoutTime("LOST"), older},
		"no time, last":       {newer, older, textWithoutTime("LOST")},
		"time zero, first":    {zeroTime, newer, older},
		"empty, first":        {{}, newer, older},
		"missing, first":      {nil, newer, older},
	} {
		t.Run(name, func(t *testing.T) {
			messageStore := newTestStore(t)
			receiveHistoryChat(messageStore, testNewChat, messages...)
			if got, want := storedIDs(t, messageStore, testNewChat), []string{"NEWER", "OLDER"}; !slices.Equal(got, want) {
				t.Errorf("stored %v, want %v", got, want)
			}
			expectChatDate(t, messageStore, testNewChat, testSentAt)
		})
	}
}

func TestAHistoryChatWithoutAnyTimeIsNotStored(t *testing.T) {
	messageStore := newTestStore(t)
	receiveHistoryChat(messageStore, testNewChat, textWithoutTime("LOST1"), textWithoutTime("LOST2"))
	receiveHistoryChat(messageStore, testNewChat)
	if ids := storedIDs(t, messageStore, testNewChat); len(ids) != 0 {
		t.Errorf("stored %v, want nothing", ids)
	}
	if _, exists := chatDates(t, messageStore)[testNewChat.String()]; exists {
		t.Errorf("stored a chat without a date")
	}
}

func TestTheHistoryDatesAChatByItsNewestMessage(t *testing.T) {
	messageStore := newTestStore(t)
	receiveHistoryChat(messageStore, testNewChat,
		textAt("MIDDLE", testSentAt.Add(-time.Hour)), textAt("NEWEST", testSentAt), textAt("OLDEST", testSentAt.Add(-2*time.Hour)))
	expectChatDate(t, messageStore, testNewChat, testSentAt)
}

func TestOlderMessagesDoNotMoveTheChatDateBack(t *testing.T) {
	messageStore := newTestStore(t)
	receiveHistoryChat(messageStore, testChat, textAt("OLD", testSentAt.Add(-24*time.Hour)))
	expectChatDate(t, messageStore, testChat, testSentAt)
	if got, want := storedIDs(t, messageStore, testChat), []string{"OLD"}; !slices.Equal(got, want) {
		t.Errorf("stored %v, want %v", got, want)
	}

	receiveHistoryChat(messageStore, testChat, textAt("NEW", testSentAt.Add(24*time.Hour)))
	expectChatDate(t, messageStore, testChat, testSentAt.Add(24*time.Hour))

	receiveLive(messageStore, "LATE", &waProto.Message{Conversation: proto.String("llega tarde")})
	expectChatDate(t, messageStore, testChat, testSentAt.Add(24*time.Hour))
}

// Dates are stored as local time with its offset, which changes twice a year: as text, 23:30-03:00 looks newer than 23:15-04:00.
func TestChatDatesAreComparedAcrossClockChanges(t *testing.T) {
	summer, winter := time.FixedZone("", -3*60*60), time.FixedZone("", -4*60*60)
	earlier := time.Date(2026, 4, 4, 23, 30, 0, 0, summer)
	later := time.Date(2026, 4, 4, 23, 15, 0, 0, winter)
	for name, order := range map[string][2]time.Time{"in order": {earlier, later}, "out of order": {later, earlier}} {
		t.Run(name, func(t *testing.T) {
			messageStore := newTestStore(t)
			for _, sentAt := range order {
				if err := messageStore.StoreChat(testNewChat.String(), testChatName, sentAt); err != nil {
					t.Fatalf("cannot store the chat: %v", err)
				}
			}
			expectChatDate(t, messageStore, testNewChat, later)
		})
	}
}

func TestAChatWithoutAReadableDateGetsOne(t *testing.T) {
	for name, stored := range map[string]any{"missing": nil, "empty": "", "damaged": "ayer"} {
		t.Run(name, func(t *testing.T) {
			messageStore := newTestStore(t)
			if _, err := messageStore.db.Exec("UPDATE chats SET last_message_time = ?", stored); err != nil {
				t.Fatalf("cannot damage the date: %v", err)
			}
			receiveHistoryChat(messageStore, testChat, textAt("MSG1", testSentAt))
			expectChatDate(t, messageStore, testChat, testSentAt)
		})
	}
}

func TestAnOlderMessageStillUpdatesTheChatName(t *testing.T) {
	const newName = "Grupo inventado, nombre nuevo"
	messageStore := newTestStore(t)
	if err := messageStore.StoreChat(testChat.String(), newName, testSentAt.Add(-time.Hour)); err != nil {
		t.Fatalf("cannot store the chat: %v", err)
	}
	var got string
	if err := messageStore.db.QueryRow("SELECT name FROM chats WHERE jid = ?", testChat.String()).Scan(&got); err != nil {
		t.Fatalf("cannot read the name: %v", err)
	}
	if got != newName {
		t.Errorf("the chat is called %q, want %q", got, newName)
	}
}
