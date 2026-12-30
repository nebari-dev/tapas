package notify

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/argoproj/notifications-engine/pkg/api"
	"github.com/argoproj/notifications-engine/pkg/services"

	"github.com/nebari-dev/javo/internal/deliver"
)

// defaultMailAfter is how long a notice waits for another channel (Slack)
// before it is mailed.
const defaultMailAfter = 2 * time.Minute

// defaultSignInAge is how old a person's last sign-in may be for them to be
// mailed, as the platform's default api.tokens.groupsMaxAge.
const defaultSignInAge = 7 * 24 * time.Hour

// mailAtOnce is the most notices one pass mails.
const mailAtOnce = 20

// maxSubject is the longest a mail's subject is, in characters.
const maxSubject = 120

// mailNotices mails the notices that wait for people with a verified address
// (internal/deliver), through the ConfigMap's email service, when it has one.
func (n *Notifier) mailNotices(ctx context.Context, factory api.Factory) error {
	a, err := factory.GetAPI()
	if err != nil {
		return err
	}
	svc, ok := a.GetNotificationServices()[emailService]
	if !ok {
		return nil
	}
	m := mailer{svc: svc, publicURL: strings.TrimRight(n.PublicURL, "/"), product: n.Product}
	_, err = deliver.Pass(ctx, n.Store.Deliveries().ByEmail(n.MailAfter, n.SignInAge), m, time.Now(), mailAtOnce)
	return err
}

// mailer is the email channel of internal/deliver.
type mailer struct {
	svc       services.NotificationService
	publicURL string
	product   string
}

func (mailer) Name() string { return emailService }

// Send mails n to its person: who it comes from and the notice's words, as
// plain text that links nothing and mentions nobody (as a failure notice's
// job text is), and the link to act on it.
func (m mailer) Send(_ context.Context, n deliver.Notice) error {
	esc := escaper(emailService)
	words := esc(n.Words)
	// A subject is one line, whatever the words hold.
	subject := strings.Join(strings.Fields(words), " ")
	if lead := deliver.Lead(n.Kind); lead != "" {
		subject = lead + ": " + subject
	}
	if utf8.RuneCountInString(subject) > maxSubject {
		subject = string([]rune(subject)[:maxSubject]) + "..."
	}
	body := []string{words, ""}
	if n.From != "" {
		body = append([]string{esc(n.From)}, body...)
	}
	if !n.DueAt.IsZero() {
		body = append(body, "Due "+n.DueAt.UTC().Format("2 Jan 2006 15:04 UTC")+".")
	}
	body = append(body, "Open it in "+m.product+": "+m.publicURL+n.Link)
	return m.svc.Send(services.Notification{Email: &services.EmailNotification{Subject: subject, Body: strings.Join(body, "\n")}},
		services.Destination{Service: emailService, Recipient: n.To})
}
