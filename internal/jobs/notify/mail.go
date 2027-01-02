package notify

import (
	"context"
	"fmt"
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

// mailAtOnce is the most mails one pass sends.
const mailAtOnce = 20

// maxLine is the longest a notice's line in a mail, or its subject, is, in
// characters.
const maxLine = 120

// SettingsPath is where a person switches these mails off, in the web UI.
const SettingsPath = "/settings/notifications"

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
	_, err = deliver.Pass(ctx, n.Store.Deliveries().ByEmail(n.MailAfter, n.SignInAge), m, time.Now, mailAtOnce)
	return err
}

// mailer is the email channel of internal/deliver.
type mailer struct {
	svc       services.NotificationService
	publicURL string
	product   string
}

func (mailer) Name() string { return emailService }

// Send mails ns, all of one person, as one mail: a line for each that says
// who or what it is about, its due date and its link, and where to switch
// these mails off. What a question asks is not in it: mail is read on
// other people's servers and locked screens, and the words are private
// between two people, so they are behind the link and its sign-in.
func (m mailer) Send(_ context.Context, ns []deliver.Notice) error {
	subject := fmt.Sprintf("%d notices from %s", len(ns), m.product)
	if len(ns) == 1 {
		subject = line(ns[0])
	}
	var body []string
	for _, n := range ns {
		body = append(body, line(n))
		if !n.DueAt.IsZero() {
			body = append(body, "Due "+n.DueAt.UTC().Format("2 Jan 2006 15:04 UTC")+".")
		}
		body = append(body, "Open it in "+m.product+": "+m.publicURL+n.Link, "")
	}
	body = append(body, "To stop these mails: "+m.publicURL+SettingsPath)
	return m.svc.Send(services.Notification{Email: &services.EmailNotification{Subject: subject, Body: strings.Join(body, "\n")}},
		services.Destination{Service: emailService, Recipient: ns[0].To})
}

// line says what n is about on one line: who asks, never what, or, when
// nobody does, its words. It links nothing and mentions nobody, whatever the
// names in it hold (as a failure notice's job text).
func line(n deliver.Notice) string {
	said := n.Words
	if n.From != "" {
		said = n.From + " has a question for you."
	}
	said = strings.Join(strings.Fields(escaper(emailService)(said)), " ")
	if lead := deliver.Lead(n.Kind); lead != "" {
		said = lead + ": " + said
	}
	if utf8.RuneCountInString(said) > maxLine {
		said = string([]rune(said)[:maxLine]) + "..."
	}
	return said
}
