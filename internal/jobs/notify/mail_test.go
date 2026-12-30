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
		Recipients: notify.NoRecipients{}, Interval: interval,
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
		Spec: model.JobSpec{DisplayName: "Trips", Template: "lab", Engine: model.EngineWorkflow, Source: model.JobSource{Path: "Workflows/trips/v1"}, Command: []string{"run"}},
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
// verified address only: who asks, as the Slack card says it, its words as
// plain text that links nothing and mentions nobody, its due date and the
// link to answer it.
func TestAQuestionReachesItsPersonByEmail(t *testing.T) {
	db := storetest.New(t)
	smtp := newSMTP(t)
	bob := signIn(t, db, "bob", "bob@example.com")
	carol := signIn(t, db, "carol", "")
	askOf(t, db, carol.Name, "Ready?", time.Time{})
	due := time.Date(2099, 1, 2, 15, 4, 0, 0, time.UTC)
	q := askOf(t, db, bob.Name, "Approve <b>@here</b> at evil.example/x?", due)
	startMail(t, db, mailConfig(smtp))

	got := smtp.wait(t)
	if got.to != "bob@example.com" || !strings.HasPrefix(got.subject, "Waiting for you: ") ||
		!strings.HasPrefix(got.body, "alice's workflow Trips asks:\nApprove &lt;b&gt;@\u200bhere&lt;/b&gt; at evil[.]example/x?") ||
		!strings.Contains(got.body, "Due 2 Jan 2099 15:04 UTC.") || !strings.Contains(got.body, "https://hub.example.com/questions/"+q.ID) || !strings.Contains(got.body, "PowerShift") {
		t.Fatalf("mailed %+v", got)
	}
	time.Sleep(10 * interval)
	if all := smtp.letters(); len(all) != 1 {
		t.Fatalf("mailed %d times: %+v", len(all), all)
	}
}
