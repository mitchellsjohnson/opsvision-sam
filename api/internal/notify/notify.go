// Package notify delivers product notifications: email through an SMTP
// server and posts to a Slack incoming webhook. It knows nothing about what
// is announced, so reminders and later comments and @mentions share it.
//
// This is product email to the people in a tenant. It is not the operations
// alarm topic that tells developers a deployment is unhealthy.
package notify

import "context"

// EmailMessage is one plain-text email. To holds bare addresses
// (user@example.test); display names are not supported.
type EmailMessage struct {
	To      []string
	Subject string
	Body    string
}

// Email sends email.
type Email interface {
	Send(ctx context.Context, m EmailMessage) error
}

// Slack posts text to a Slack incoming webhook. The URL is a secret and is
// never logged or put in an error by an implementation here.
type Slack interface {
	// Post sends text, written in Slack's mrkdwn, to webhookURL. Callers
	// escape any untrusted part of text with EscapeSlack.
	Post(ctx context.Context, webhookURL, text string) error
}
