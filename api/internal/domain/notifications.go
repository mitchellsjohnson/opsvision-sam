package domain

import "time"

// SlackWebhook is a tenant's optional Slack incoming webhook. The URL is a
// secret: anyone holding it can post to the channel. Sealed is the URL
// encrypted by an assistant.Sealer; the plaintext is never stored. Host and
// Last4 (the end of the URL) are kept so an admin can tell what is saved
// without the URL ever being shown again.
type SlackWebhook struct {
	Sealed    []byte
	Host      string
	Last4     string
	UpdatedBy string
	UpdatedAt time.Time
}
