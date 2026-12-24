package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/dynolabs-io/cinova/backend/internal/telemetry"
)

const (
	expoBaseURL = "https://exp.host/--/api/v2/push"

	// Limits of the Expo push service, per request.
	maxMessages = 100
	maxReceipts = 1000

	// errDeviceNotRegistered means the app was removed or permission was withdrawn.
	errDeviceNotRegistered = "DeviceNotRegistered"
)

// Message is one push notification in the format of the Expo push service.
type Message struct {
	To        string      `json:"to"`
	Title     string      `json:"title"`
	Body      string      `json:"body"`
	Data      MessageData `json:"data"`
	Sound     string      `json:"sound"`
	ChannelID string      `json:"channelId"` // Android; created in mobile/services/notifications.ts
	TTL       int         `json:"ttl"`       // seconds

	alertIDs []int64
}

// MessageData tells the app what to open when the notification is tapped.
type MessageData struct {
	Screen string `json:"screen"` // "movie" or "watchlist"
	TMDBID int64  `json:"tmdbId,omitempty"`
}

// Ticket is Expo's answer for one message, both on sending and in the later receipt.
type Ticket struct {
	Status  string `json:"status"` // "ok" or "error"
	ID      string `json:"id"`
	Message string `json:"message"`
	Details struct {
		Error string `json:"error"`
	} `json:"details"`
}

// ExpoClient talks to the Expo push service.
type ExpoClient struct {
	baseURL     string
	accessToken string
	http        *http.Client
}

// NewExpoClient creates a client. accessToken is only needed when "enhanced
// security for push notifications" is switched on in the Expo account.
func NewExpoClient(accessToken string) *ExpoClient {
	return &ExpoClient{
		baseURL:     expoBaseURL,
		accessToken: accessToken,
		http:        &http.Client{Timeout: 30 * time.Second, Transport: telemetry.Outgoing{}},
	}
}

// Send submits up to maxMessages messages and returns one ticket per message, in order.
func (c *ExpoClient) Send(ctx context.Context, messages []Message) ([]Ticket, error) {
	var tickets []Ticket
	if err := c.post(ctx, "/send", messages, &tickets); err != nil {
		return nil, err
	}
	if len(tickets) != len(messages) {
		return nil, fmt.Errorf("expo push: %d tickets for %d messages", len(tickets), len(messages))
	}
	return tickets, nil
}

// Receipts returns the delivery results for up to maxReceipts ticket IDs.
// Tickets without a result yet are missing from the map.
func (c *ExpoClient) Receipts(ctx context.Context, ticketIDs []string) (map[string]Ticket, error) {
	var receipts map[string]Ticket
	err := c.post(ctx, "/getReceipts", map[string][]string{"ids": ticketIDs}, &receipts)
	return receipts, err
}

func (c *ExpoClient) post(ctx context.Context, path string, body, dst interface{}) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("expo push: encode: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("expo push: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if c.accessToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.accessToken)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("expo push: %w", err)
	}
	defer resp.Body.Close()

	var envelope struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	decodeErr := json.NewDecoder(resp.Body).Decode(&envelope)
	if len(envelope.Errors) > 0 {
		return fmt.Errorf("expo push: status %d: %s: %s", resp.StatusCode, envelope.Errors[0].Code, envelope.Errors[0].Message)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("expo push: status %d", resp.StatusCode)
	}
	if decodeErr != nil {
		return fmt.Errorf("expo push: decode: %w", decodeErr)
	}
	if err := json.Unmarshal(envelope.Data, dst); err != nil {
		return fmt.Errorf("expo push: decode data: %w", err)
	}
	return nil
}
