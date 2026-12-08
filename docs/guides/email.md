---
summary: 'Send email from a Go app over SMTP in a Tifa app: SMTP, mail.go, a queue message, the same transaction'
description: 'Send welcome mails, receipts and reset links over SMTP from a Go app without making visitors wait, and without losing a mail when the mail server is down.'
audience: app
order: 5
read_when:
  - Sending a welcome mail, a receipt, a password reset or any other mail from a Tifa app
  - Adding SMTP settings, or keeping an SMTP password out of the code
  - A mail must not be lost when the mail server is down or the program restarts
  - Writing Go tests for code that sends mail
---

# Sending email

To send email from a Go app, use the SMTP server of a mail provider and send from a queue, so the visitor never waits and a mail is not lost when the mail server is down. Tifa has no mailer of its own.

The flow: a handler publishes a message with the mail in the same transaction as its change. The worker of the queue in [Background jobs and cron](jobs.md) takes the message and sends it. If the mail server fails, the message is tried again later.

The code is from a scratch app made with `tifa new` (module `example.com/notes`), with the database of [SQLite in production](database.md) and the `Mails` queue of [Background jobs and cron](jobs.md#start-the-queue-in-onstart).

## The library

Use [go-mail](https://github.com/wneessen/go-mail) (`github.com/wneessen/go-mail`). It is pure Go, so `CGO_ENABLED=0` still works, and it takes care of what is easy to get wrong by hand: encoding a subject or body in Chinese, STARTTLS, and TLS from the first byte on port 465. The standard library has `net/smtp`, but its own documentation says it is frozen and takes no new features, and it leaves building a correct message to you.

```sh
go get github.com/wneessen/go-mail@v0.8.1
```

The examples use v0.8.1. Check the [documentation](https://pkg.go.dev/github.com/wneessen/go-mail) when you upgrade.

## Settings

The host, port and password are different on every machine, so they are options of the app ([Options of the app](../build-and-deploy/config.md#options-of-the-app)):

```go
// options.go
var (
	// SMTPHost is the mail server. Empty means mail is written to the log and not sent.
	SMTPHost = tifa.String("smtp.host", "", "SMTP server host, empty to log mail instead of sending it")
	SMTPPort = tifa.Int("smtp.port", 587, "SMTP server port")
	// SMTPTLS is starttls (port 587), tls (port 465, TLS from the first byte) or none (a local
	// mail catcher only).
	SMTPTLS  = tifa.String("smtp.tls", "starttls", "How to secure the connection: starttls, tls or none")
	SMTPUser = tifa.String("smtp.user", "", "SMTP user name")
	// SMTPPassword comes from the environment, .env or the file of -c, never from a flag.
	SMTPPassword = tifa.Secret("smtp.password", "SMTP password")
	// MailFrom is the sender address of every mail.
	MailFrom = tifa.String("mail.from", "notes@example.com", "Sender address of mail")
)
```

On the server:

```sh
# .env, in the folder the program runs in. Not in git.
SMTP_HOST=smtp.example.com
SMTP_USER=notes@example.com
SMTP_PASSWORD=...
MAIL_FROM=notes@example.com
```

- **Keep the password out of the code.** `tifa.Secret` has no default, and the program refuses it as a flag, which shows in the process list. Use the environment or the `.env` file of the working folder ([.env](../build-and-deploy/config.md#env)). `tifa.yaml` holds only settings of Tifa, so it is not a place for it. `./myapp config` says where the password came from and leaves it out.
- **An empty `smtp.host` sends nothing.** The mail is written to the log with its text. That is what you want under `tifa dev` and in a first deploy, but do not leave it on in production, since a reset link would sit in the log.
- **Use the SMTP service of a mail provider** and send from an address on a domain you own, with the SPF and DKIM records the provider tells you to set. Mail sent straight from a small VPS often lands in spam, and some hosts block outgoing port 25. Providers take port 587 (`starttls`) or 465 (`tls`).
- A wrong `smtp.tls` should stop the app at start, not at the first mail. `OnStart` calls `ClientOptions` (below) and returns its error.

## mail.go

`mail.go` at the root is a shared resource of the app ([Project structure](../start/structure.md#2-shared-resources-and-other-dependencies)):

```go
// mail.go
package notes

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	netmail "net/mail"
	"time"

	"github.com/liustack/sqlite/queue"
	"github.com/wneessen/go-mail"
)

// Mail is one plain text message.
type Mail struct {
	To      string `json:"to"`
	Subject string `json:"subject"`
	Text    string `json:"text"`
}

// SendMail delivers m. Tests replace it with a function that records the mail.
var SendMail = sendSMTP

// QueueMail publishes a message that sends m. Pass the transaction of the change that causes the
// mail, and the mail is queued if and only if the change is saved. The request does not wait for
// the mail server.
func QueueMail(ctx context.Context, tx *sql.Tx, m Mail) error {
	// A malformed address would fail 20 times and then sit among the dead messages. Refuse it
	// here, where the caller can still tell the visitor. This checks the syntax only.
	if _, err := netmail.ParseAddress(m.To); err != nil {
		return fmt.Errorf("mail: recipient: %w", err)
	}
	body, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return Mails.PublishTx(ctx, tx, body)
}

// MailJob handles a message of the queue Mails. An error makes the message come again later.
func MailJob(ctx context.Context, msg *queue.Message) error {
	var m Mail
	if err := json.Unmarshal(msg.Body, &m); err != nil {
		return queue.NoRetry(err) // it never parses, so it is dead now
	}
	return SendMail(ctx, m)
}

func sendSMTP(ctx context.Context, m Mail) error {
	if SMTPHost == "" {
		slog.InfoContext(ctx, "mail not sent, smtp.host is empty", "to", m.To, "subject", m.Subject, "text", m.Text)
		return nil
	}
	msg := mail.NewMsg()
	if err := msg.From(MailFrom); err != nil {
		return err
	}
	if err := msg.To(m.To); err != nil {
		return err
	}
	msg.Subject(m.Subject)
	msg.SetBodyString(mail.TypeTextPlain, m.Text)

	opts, err := ClientOptions()
	if err != nil {
		return err
	}
	c, err := mail.NewClient(SMTPHost, opts...)
	if err != nil {
		return fmt.Errorf("mail: %w", err)
	}
	return c.DialAndSendWithContext(ctx, msg)
}

// ClientOptions turns the options into the options of the SMTP client. OnStart calls it too, so
// a wrong value stops the app at start and not at the first mail.
func ClientOptions() ([]mail.Option, error) {
	opts := []mail.Option{mail.WithPort(SMTPPort), mail.WithTimeout(20 * time.Second)}
	switch SMTPTLS {
	case "starttls":
		opts = append(opts, mail.WithTLSPolicy(mail.TLSMandatory))
	case "tls":
		opts = append(opts, mail.WithSSL())
	case "none":
		opts = append(opts, mail.WithTLSPolicy(mail.NoTLS))
	default:
		return nil, fmt.Errorf("smtp.tls is %q, want starttls, tls or none", SMTPTLS)
	}
	if SMTPUser != "" {
		opts = append(opts, mail.WithSMTPAuth(mail.SMTPAuthAutoDiscover), mail.WithUsername(SMTPUser), mail.WithPassword(SMTPPassword))
	}
	return opts, nil
}
```

```go
// app/hooks.go, at the start of OnStart
if _, err := notes.ClientOptions(); err != nil {
	return err
}
```

`Mails` is the queue `mail` that `OpenQueues` opens, and `startBackground` starts its worker with `consume(ctx, notes.Mails, notes.MailJob)` ([Background jobs and cron](jobs.md#start-the-queue-in-onstart)).

Decisions in it:

- **A new connection for each mail.** `DialAndSendWithContext` connects, sends and closes. A small app sends few mails, and nothing stays open between them to break. Keep one connection open only when you send in bursts.
- **TLS is required** with `starttls` (`TLSMandatory`): if the server does not offer it, the send fails and the message is tried again, instead of the password going out in the clear. `none` is for a catcher on your own machine.
- **Plain text first.** The mail is `text/plain`. For an HTML part, go-mail has `msg.AddAlternativeString(mail.TypeTextHTML, html)` after `SetBodyString`. Build the HTML with `html/template`, so what a visitor typed is escaped.
- **The retry covers a down server, not a malformed address.** Every error makes the message come again, after longer and longer waits, up to 20 takes over about 6 days. Then the message is dead and the mail is never sent ([dead messages](jobs.md#retries-and-dead-messages)). A malformed address is refused earlier, in `QueueMail`, with `net/mail`. That checks the syntax only: an address that is well formed but does not exist is queued, and the mail server turns it down at send time.
- **The mail is at least once.** If the program dies after the server took the mail and before the queue wrote that down, the mail goes out twice. For mails where that matters, put an id in the text, or keep the sending state in your own table.
- **Date, Message-ID and the encoding of a Chinese subject** are added by go-mail.

## Queue a mail from a handler

In the same transaction as the change ([a transaction](database.md#several-statements-at-once)):

```go
// app/todos/todo.go
func AddTodo(ctx context.Context, title string) (Todo, error) {
	t := Todo{Title: strings.TrimSpace(title)}
	tx, err := notes.DB.BeginTx(ctx, nil)
	if err != nil {
		return Todo{}, err
	}
	defer tx.Rollback()
	err = tx.QueryRowContext(ctx, `INSERT INTO todos (title, created_at) VALUES (?, strftime('%Y-%m-%dT%H:%M:%SZ', 'now')) RETURNING id`, t.Title).Scan(&t.ID)
	if err != nil {
		return Todo{}, err
	}
	if notes.MailNotify != "" {
		m := notes.Mail{To: notes.MailNotify, Subject: "New todo: " + t.Title, Text: "Someone added a todo:\n\n" + t.Title + "\n"}
		if err := notes.QueueMail(ctx, tx, m); err != nil {
			return Todo{}, err
		}
	}
	return t, tx.Commit()
}
```

`MailNotify` is one more option (`tifa.String("mail.notify", "", ...)`): empty sends none. The handler answers as soon as the transaction commits. Either the todo and its mail are both saved or neither is.

A mail to a visitor, such as a receipt, is queued the same way, with the visitor's address in `To`. A mail the visitor asked for (a password reset) is still a message: the page says "we are sending it", and the mail usually arrives within seconds. Nothing guarantees that it arrives at all, or when: a down mail server or a refused address delays it, and after 20 takes it is dropped.

## Test without sending

Three levels, from cheap to thorough.

**1. The code that queues a mail.** Count the waiting messages. No mail code runs:

```go
// app/todos/todo_test.go
func TestAddTodoQueuesAMailOnlyWhenAskedTo(t *testing.T) {
	testdb.Use(t)
	ctx := context.Background()
	count := func() int {
		stats, err := notes.Mails.Stats(ctx) // no worker runs, so every mail waits
		if err != nil {
			t.Fatal(err)
		}
		return stats[0].Waiting
	}
	if _, err := AddTodo(ctx, "No mail"); err != nil || count() != 0 {
		t.Fatalf("without mail.notify: %d mails queued, %v", count(), err)
	}
	old := notes.MailNotify
	notes.MailNotify = "me@example.com"
	t.Cleanup(func() { notes.MailNotify = old })
	if _, err := AddTodo(ctx, "With mail"); err != nil || count() != 1 {
		t.Fatalf("with mail.notify: %d mails queued, %v", count(), err)
	}
}
```

**2. The handler.** Replace `SendMail`, run a `Consume` on `notes.Mails` as the test in [Background jobs and cron](jobs.md#test-it) does, queue a mail, then check that the mail was sent. Put the replacement in the `testdb` package of the database guide so every test can use it:

```go
// testdb/testdb.go
// CaptureMail replaces notes.SendMail for the length of the test and returns a function that
// gives the mail it was asked to send so far. Handlers run at the same time, so the order is
// not fixed.
func CaptureMail(t *testing.T) func() []notes.Mail {
	t.Helper()
	var (
		mu   sync.Mutex
		sent []notes.Mail
	)
	old := notes.SendMail
	notes.SendMail = func(_ context.Context, m notes.Mail) error {
		mu.Lock()
		defer mu.Unlock()
		sent = append(sent, m)
		return nil
	}
	t.Cleanup(func() { notes.SendMail = old })
	return func() []notes.Mail {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(sent)
	}
}
```

**3. The SMTP code itself.** A fake server on a local port that takes one message, with `smtp.tls` set to `none`. This test is what shows that the settings, the library and the message fit together:

```go
// mail_test.go
// smtpSink listens on a local port, speaks just enough SMTP to take one message, and sends the
// whole conversation on the returned channel.
func smtpSink(t *testing.T) (port int, got <-chan string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	out := make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		r := bufio.NewReader(conn)
		var seen strings.Builder
		say := func(s string) { conn.Write([]byte(s + "\r\n")) }
		say("220 sink ready")
		inData := false
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				break
			}
			seen.WriteString(line)
			switch cmd := strings.ToUpper(strings.TrimSpace(line)); {
			case inData:
				if cmd == "." {
					inData = false
					say("250 queued")
				}
			case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
				say("250 sink")
			case cmd == "DATA":
				inData = true
				say("354 go ahead")
			case cmd == "QUIT":
				say("221 bye")
				out <- seen.String()
				return
			default:
				say("250 ok")
			}
		}
		out <- seen.String()
	}()
	return ln.Addr().(*net.TCPAddr).Port, out
}

func TestSendSMTPDeliversToTheServer(t *testing.T) {
	port, got := smtpSink(t)
	oh, op, ot := SMTPHost, SMTPPort, SMTPTLS
	SMTPHost, SMTPPort, SMTPTLS = "127.0.0.1", port, "none"
	t.Cleanup(func() { SMTPHost, SMTPPort, SMTPTLS = oh, op, ot })
	err := sendSMTP(context.Background(), Mail{To: "you@example.com", Subject: "Hello 你好", Text: "Body text"})
	if err != nil {
		t.Fatal(err)
	}
	var talk string
	select {
	case talk = <-got:
	case <-time.After(3 * time.Second):
		t.Fatal("the server saw nothing")
	}
	for _, want := range []string{"RCPT TO:<you@example.com>", "MAIL FROM:<notes@example.com>", "Subject: ", "Body text"} {
		if !strings.Contains(talk, want) {
			t.Errorf("the conversation lacks %q:\n%s", want, talk)
		}
	}
}
```

This test does not cover the login or TLS, since the sink speaks neither. Check those once by hand against the real server, with a mail to yourself.

## Try it

Run a sink like it as a small program on port 2525, one that keeps accepting messages, start the built app with `SMTP_HOST=127.0.0.1 SMTP_PORT=2525 SMTP_TLS=none MAIL_NOTIFY=me@example.com`, and add a todo. The sink prints the message, with the subject encoded as `=?UTF-8?q?...?=` and the body as quoted-printable. Stop the sink, add another todo, and the log has a line whose message is `queue` and whose `err` says `handler failed, the message comes again at`, a time and `connection refused`. Stop and start the app, bring the sink back, and the mail arrives after its retry time.
