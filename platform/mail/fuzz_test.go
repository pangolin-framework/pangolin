package mail_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/platform/mail"
)

func FuzzValidateAndBuildMIME(f *testing.F) {
	f.Add("sender@example.com", "Sender", "to@example.com", "Hello", "plain body", "X-Tag", "ok", "file.txt", "cid1")
	f.Add("a@example.com", "Bad\r\nName", "b@example.com", "Sub\nInject", "body", "X-A", "v\r", "f\n.txt", "c\x00")
	f.Add("", "", "", "", "", "", "", "", "")
	f.Fuzz(func(t *testing.T, from, fromName, to, subject, body, hdrK, hdrV, filename, cid string) {
		msg := mail.Message{
			From:              from,
			FromName:          fromName,
			To:                []string{to},
			Subject:           subject,
			TextBody:          body,
			Headers:           map[string]string{hdrK: hdrV},
			Attachments:       []mail.Attachment{{Filename: filename, Data: []byte("x")}},
			InlineAttachments: []mail.InlineAttachment{{ContentID: cid, Filename: filename, Data: []byte("y")}},
		}
		err := mail.Validate(msg, mail.DefaultMaxAttachmentBytes)
		if err == nil {
			if strings.ContainsAny(fromName+subject+hdrK+hdrV+filename+cid, "\r\n\x00") {
				t.Fatalf("CRLF/NUL input passed Validate: %+v", msg)
			}
			raw, rcpts, bErr := mail.BuildMIME(msg, mail.DefaultMaxAttachmentBytes)
			if bErr != nil || len(raw) == 0 || len(rcpts) == 0 {
				t.Fatalf("BuildMIME failed after valid Validate: err=%v len(raw)=%d rcpts=%v", bErr, len(raw), rcpts)
			}
		} else if !errors.Is(err, mail.ErrInvalid) && !errors.Is(err, mail.ErrHeaderInjection) && !errors.Is(err, mail.ErrTooLarge) {
			t.Fatalf("unexpected error sentinel: %v", err)
		}
	})
}
