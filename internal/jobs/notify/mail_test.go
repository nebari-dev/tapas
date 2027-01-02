package notify_test

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubefake "k8s.io/client-go/kubernetes/fake"

	"github.com/nebari-dev/javo/internal/jobs/notify"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// smtpServer is a mail server that takes every message, without TLS or
// sign-in, and keeps what it took.
type smtpServer struct {
	addr string
	mu   sync.Mutex
	got  []letter
	took chan struct{}
}

// letter is one message the server took.
type letter struct{ to, subject, body string }

func newSMTP(t *testing.T) *smtpServer {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &smtpServer{addr: l.Addr().String(), took: make(chan struct{}, 16)}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go s.serve(c)
		}
	}()
	return s
}

func (s *smtpServer) serve(c net.Conn) {
	defer c.Close()
	r := bufio.NewReader(c)
	say := func(line string) { fmt.Fprintf(c, "%s\r\n", line) }
	say("220 mail.example.com ready")
	var to string
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		cmd := strings.ToUpper(strings.TrimSpace(line))
		switch {
		case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
			say("250 mail.example.com")
		case strings.HasPrefix(cmd, "RCPT TO:"):
			to = strings.Trim(strings.TrimSpace(line)[len("RCPT TO:"):], "<>")
			say("250 ok")
		case cmd == "DATA":
			say("354 go on")
			var data strings.Builder
			for {
				l, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
				data.WriteString(strings.TrimPrefix(l, "."))
			}
			m, err := mail.ReadMessage(strings.NewReader(data.String()))
			if err != nil {
				say("554 unreadable")
				continue
			}
			body, _ := io.ReadAll(quotedprintable.NewReader(m.Body))
			subject, _ := new(mime.WordDecoder).DecodeHeader(m.Header.Get("Subject"))
			s.mu.Lock()
			s.got = append(s.got, letter{to: to, subject: subject, body: strings.ReplaceAll(string(body), "\r\n", "\n")})
			s.mu.Unlock()
			s.took <- struct{}{}
			say("250 taken")
		case cmd == "QUIT":
			say("221 bye")
			return
		default:
			say("250 ok")
		}
	}
}

func (s *smtpServer) letters() []letter {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]letter(nil), s.got...)
}

func (s *smtpServer) wait(t *testing.T) letter {
	t.Helper()
	select {
	case <-s.took:
	case <-time.After(10 * time.Second):
		t.Fatal("no mail")
	}
	got := s.letters()
	return got[len(got)-1]
}

// mailConfig has an email service that sends through s, and nothing else.
func mailConfig(s *smtpServer) *corev1.ConfigMap {
	host, port, _ := net.SplitHostPort(s.addr)
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "javo-notifications", Namespace: relNS},
		Data:       map[string]string{"service.email": "host: " + host + "\nport: " + port + "\nfrom: hub@example.com\n"},
	}
}

func startMail(t *testing.T, db *store.Store, cm *corev1.ConfigMap) {
	t.Helper()
	n, err := notify.New(notify.Config{
		Store: db, Kube: kubefake.NewClientset(cm), Namespace: relNS,
		ConfigMapName: "javo-notifications", SecretName: "javo-notifications",
		Interval:  interval,
		PublicURL: "https://hub.example.com", Product: "PowerShift", MailAfter: time.Nanosecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(bg)
	done := make(chan struct{})
	go func() { defer close(done); _ = n.Start(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
}

// signIn stores a person with email as their verified address ("" for none).
func signIn(t *testing.T, db *store.Store, username, email string) model.Person {
	t.Helper()
	p, err := db.People(store.IDRange{First: 300000, Last: 399999}).Ensure(bg,
		store.Claims{Issuer: "https://idp.example", Subject: "u-" + username, Username: username, Email: email})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// askOf has alice's workflow ask person text.
func askOf(t *testing.T, db *store.Store, person, text string, due time.Time) model.Question {
	t.Helper()
	j, err := db.Jobs().Create(bg, model.Actor{Person: "alice"}, &model.Job{
		Namespace: "javo-apps", Name: "trips-" + person, Owner: "alice",
		Spec: model.JobSpec{DisplayName: "Trips <@here>\nevil.example/x", Template: "lab", Engine: model.EngineWorkflow, Source: model.JobSource{Path: "Workflows/trips/v1"}, Command: []string{"run"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	q, err := db.Questions().Ask(bg, model.Actor{Person: "alice"}, model.Question{JobID: j.ID, Owner: "alice", Person: person, AskedAs: person, Text: text, DueAt: due})
	if err != nil {
		t.Fatal(err)
	}
	return q
}

// A question reaches a person without Slack by email, once, at their
// verified address only: who asks, its due date and the link to answer it.
// What it asks is private and stays behind the link; the names in the mail
// link nothing and mention nobody.
func TestAQuestionReachesItsPersonByEmail(t *testing.T) {
	db := storetest.New(t)
	smtp := newSMTP(t)
	bob := signIn(t, db, "bob", "bob@example.com")
	carol := signIn(t, db, "carol", "")
	askOf(t, db, carol.Name, "Ready?", time.Time{})
	due := time.Date(2099, 1, 2, 15, 4, 0, 0, time.UTC)
	q := askOf(t, db, bob.Name, "Is the merger off?", due)
	startMail(t, db, mailConfig(smtp))

	got := smtp.wait(t)
	line := "Waiting for you: alice's workflow Trips <@\u200bhere> evil[.]example/x has a question for you."
	line = strings.NewReplacer("<", "&lt;", ">", "&gt;").Replace(line)
	want := line + "\nDue 2 Jan 2099 15:04 UTC.\nOpen it in PowerShift: https://hub.example.com/questions/" + q.ID +
		"\n\nTo stop these mails: https://hub.example.com/settings/notifications"
	if got.to != "bob@example.com" || got.subject != line || strings.TrimSpace(got.body) != want {
		t.Fatalf("mailed %+v, want %q", got, want)
	}
	time.Sleep(10 * interval)
	if all := smtp.letters(); len(all) != 1 {
		t.Fatalf("mailed %d times: %+v", len(all), all)
	}
}

// Several notices that wait for one person go in one mail, whose subject
// says how many.
func TestWhatWaitsForAPersonGoesInOneMail(t *testing.T) {
	db := storetest.New(t)
	smtp := newSMTP(t)
	bob := signIn(t, db, "bob", "bob@example.com")
	first := askOf(t, db, bob.Name, "One?", time.Time{})
	j := ownJob(t, db, bob.Name)
	run := finish(t, db, j, "n-1", model.RunOutcomeFailed, "")
	startMail(t, db, mailConfig(smtp))

	got := smtp.wait(t)
	if got.subject != "2 notices from PowerShift" || !strings.Contains(got.body, "/questions/"+first.ID) ||
		!strings.Contains(got.body, "Nightly report failed.") || !strings.Contains(got.body, "/jobs/nightly/runs/"+run.ID) {
		t.Fatalf("mailed %+v", got)
	}
	time.Sleep(10 * interval)
	if all := smtp.letters(); len(all) != 1 {
		t.Fatalf("mailed %d times: %+v", len(all), all)
	}
}

// ownJob is owner's job nightly, which tells them when a run fails.
func ownJob(t *testing.T, db *store.Store, owner string) model.Job {
	t.Helper()
	j, err := db.Jobs().Create(bg, model.Actor{Person: owner}, &model.Job{
		Namespace: "javo-apps", Name: "nightly", Owner: owner,
		Spec: model.JobSpec{DisplayName: "Nightly report", Template: "lab", Engine: "command", Command: []string{"run"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return j
}

// A failed run is mailed to the recipients the operator configured and to the
// job's owner, who gets one mail also when the operator named them too.
func TestAFailedRunIsMailedToItsOwnerOnce(t *testing.T) {
	db := storetest.New(t)
	smtp := newSMTP(t)
	bob := signIn(t, db, "bob", "bob@example.com")
	cm := mailConfig(smtp)
	cm.Data["template.on-run-failed"] = "email:\n  subject: 'Ops: {{.job.displayName}}'\n  body: 'failed'\n"
	cm.Data["trigger.on-run-failed"] = configMap("").Data["trigger.on-run-failed"]
	cm.Data["subscriptions"] = "- recipients: ['email:ops@example.com', 'email:Bob@example.com']\n  triggers: [on-run-failed]\n"
	run := finish(t, db, ownJob(t, db, bob.Name), "n-1", model.RunOutcomeFailed, "")
	startMail(t, db, cm)
	waitNotified(t, db, run.ID)
	smtp.wait(t)
	smtp.wait(t)
	time.Sleep(10 * interval)
	got := map[string][]string{}
	for _, l := range smtp.letters() {
		got[strings.ToLower(l.to)] = append(got[strings.ToLower(l.to)], l.subject)
	}
	if len(got) != 2 || !slices.Equal(got["ops@example.com"], []string{"Ops: Nightly report"}) || !slices.Equal(got["bob@example.com"], []string{"Nightly report failed."}) {
		t.Fatalf("mailed %v", got)
	}
}
