package email

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/sesv2"
	"github.com/aws/aws-sdk-go-v2/service/sesv2/types"
	"github.com/binary141/avenue/shared"
)

// sesTimeout bounds each AWS call so a stalled connection can't hang a
// request or goroutine forever.
const sesTimeout = 15 * time.Second

// SESSender sends emails via AWS Simple Email Service (SES v2).
type SESSender struct {
	client *sesv2.Client
	from   string
}

// NewSESSender creates a SESSender from environment variables:
//
//	SES_FROM       - the From address (required)
//	AWS_REGION     - AWS region (required, or set via standard AWS env/config)
//	AWS_ACCESS_KEY_ID / AWS_SECRET_ACCESS_KEY - credentials (or use IAM role)
func NewSESSender() (*SESSender, error) {
	from := shared.GetEnv("SES_FROM", "")
	if from == "" {
		return nil, errors.New("email: SES_FROM is not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), sesTimeout)
	defer cancel()

	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("email: failed to load AWS config: %w", err)
	}

	return &SESSender{
		client: sesv2.NewFromConfig(cfg),
		from:   from,
	}, nil
}

// Send delivers the message via AWS SES.
func (s *SESSender) Send(msg Message) error {
	body := &types.Body{}

	if msg.HTML != "" {
		body.Html = &types.Content{Data: aws.String(msg.HTML)}
	}
	if msg.Text != "" {
		body.Text = &types.Content{Data: aws.String(msg.Text)}
	}

	input := &sesv2.SendEmailInput{
		FromEmailAddress: aws.String(s.from),
		Destination: &types.Destination{
			ToAddresses: []string{msg.To},
		},
		Content: &types.EmailContent{
			Simple: &types.Message{
				Subject: &types.Content{Data: aws.String(msg.Subject)},
				Body:    body,
			},
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), sesTimeout)
	defer cancel()

	if _, err := s.client.SendEmail(ctx, input); err != nil {
		return fmt.Errorf("email: unable to send '%s' to '%s' via SES: %w", msg.Subject, msg.To, err)
	}
	return nil
}
