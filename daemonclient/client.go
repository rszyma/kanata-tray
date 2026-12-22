package daemonclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/rszyma/kanata-tray/controlserver"
	"github.com/rszyma/kanata-tray/supervisor"
)

// Client of the control API.
type Client struct {
	base string
	http *http.Client
}

// addr is `host:port`, or the path of a Unix socket if it contains a "/".
func NewClient(addr string) *Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	base := "http://" + addr
	if strings.Contains(addr, "/") {
		var dialer net.Dialer
		transport.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", addr)
		}
		base = "http://localhost"
	}
	return &Client{
		base: base,
		http: &http.Client{Transport: transport, Timeout: 10 * time.Second},
	}
}

func (c *Client) get(path string) ([]byte, error) {
	resp, err := c.http.Get(c.base + path)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if resp.StatusCode != http.StatusOK {
		var generic controlserver.GenericResponse[*struct{}]
		if json.Unmarshal(body, &generic) == nil && generic.Message != "" {
			return nil, fmt.Errorf("%s: %s", path, generic.Message)
		}
		return nil, fmt.Errorf("%s: %s", path, resp.Status)
	}
	return body, nil
}

func (c *Client) TogglePreset(presetName string) (string, error) {
	body, err := c.get("/toggle/" + url.PathEscape(presetName))
	if err != nil {
		return "", err
	}
	var resp controlserver.GenericResponse[*struct{}]
	if err := json.Unmarshal(body, &resp); err != nil {
		return "", fmt.Errorf("/toggle: bad response: %w", err)
	}
	return resp.Message, nil
}

func (c *Client) KanataLogFile(presetName string) (string, error) {
	return "", errors.New("viewing kanata logs of a daemon is not implemented yet")
}

func (c *Client) Subscribe() ([]supervisor.PresetInfo, <-chan supervisor.Event, func(), error) {
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/events", nil)
	if err != nil {
		cancel()
		return nil, nil, nil, err
	}
	// No timeout: /events stays open.
	resp, err := (&http.Client{Transport: c.http.Transport}).Do(req)
	if err != nil {
		cancel()
		return nil, nil, nil, err
	}
	dec := json.NewDecoder(resp.Body)
	var first controlserver.StreamItem
	err = dec.Decode(&first)
	if err == nil && first.Snapshot == nil {
		err = errors.New("first line has no snapshot")
	}
	if err != nil {
		resp.Body.Close()
		cancel()
		return nil, nil, nil, fmt.Errorf("/events: no snapshot (%s): %w", resp.Status, err)
	}

	events := make(chan supervisor.Event)
	go func() {
		defer close(events)
		defer resp.Body.Close()
		for {
			var item controlserver.StreamItem
			if dec.Decode(&item) != nil {
				return
			}
			select {
			case events <- item.Event:
			case <-ctx.Done():
				return
			}
		}
	}()
	return first.Snapshot.Presets, events, cancel, nil
}
