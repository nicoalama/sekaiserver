package client

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"sync"
	"time"

	"sekailink/server/internal/config"
	"sekailink/server/internal/protocol"
	"sekailink/server/internal/proxy"

	"github.com/gorilla/websocket"
)

const (
	reconnectDelay = 5 * time.Second
	writeTimeout   = 30 * time.Second
	maxConcurrent  = 10
	// Igual que el core (issue #11): ping cada 30 s mantiene viva la
	// conexión tras proxies idle (Cloudflare corta a los ~100 s), y
	// pongWait es el deadline máximo sin señal del otro extremo.
	writeWait         = 10 * time.Second
	maxWSMessageBytes = 16 << 20 // 16 MiB
)

// Son vars (no consts) para que los tests puedan acortar los tiempos.
var (
	pingInterval = 30 * time.Second
	pongWait     = 75 * time.Second
)

type Client struct {
	cfg    *config.Config
	p      *proxy.Proxy
	done   chan struct{}
	conn   *websocket.Conn
	connMu sync.Mutex
	sem    chan struct{}

	// Una entrada por request en curso: el core manda `cancel` cuando
	// su cliente HTTP se desconecta y acá abortamos contra el backend.
	cancelMu sync.Mutex
	cancels  map[string]context.CancelFunc
}

func New(cfg *config.Config) *Client {
	target := fmt.Sprintf("http://%s:%d", cfg.LocalHost, cfg.LocalPort)
	return &Client{
		cfg:     cfg,
		p:       proxy.New(target, cfg.MaxBodySizeMB),
		done:    make(chan struct{}),
		sem:     make(chan struct{}, maxConcurrent),
		cancels: make(map[string]context.CancelFunc),
	}
}

// registerCancel crea el contexto cancelable de un request y lo
// registra para poder abortarlo cuando llega un `cancel` del core.
func (c *Client) registerCancel(id string) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	c.cancelMu.Lock()
	if c.cancels == nil {
		c.cancels = make(map[string]context.CancelFunc)
	}
	c.cancels[id] = cancel
	c.cancelMu.Unlock()
	return ctx, cancel
}

// unregisterCancel retira el registro y libera el contexto.
func (c *Client) unregisterCancel(id string) {
	c.cancelMu.Lock()
	cancel := c.cancels[id]
	delete(c.cancels, id)
	c.cancelMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// cancelRequest aborta el backend request si sigue en curso.
func (c *Client) cancelRequest(id string) {
	c.cancelMu.Lock()
	cancel := c.cancels[id]
	delete(c.cancels, id)
	c.cancelMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (c *Client) send(msg protocol.Message) error {
	c.connMu.Lock()
	defer c.connMu.Unlock()
	if c.conn == nil {
		return fmt.Errorf("not connected")
	}
	c.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	return c.conn.WriteJSON(msg)
}

// pingLoop manda pings periódicos al core (issue #11). El core hace
// lo mismo hacia acá: si el otro extremo deja de responder pongs,
// su deadline de lectura vence y reconectar es responsabilidad de
// este lado (Run vuelve a llamar connectAndServe).
func (c *Client) pingLoop(conn *websocket.Conn, stop <-chan struct{}) {
	ticker := time.NewTicker(pingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-c.done:
			return
		case <-ticker.C:
			if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(writeWait)); err != nil {
				log.Printf("ws ping to relay failed: %v", err)
				conn.Close()
				return
			}
		}
	}
}

func (c *Client) wsURL() string {
	scheme := c.cfg.RelayScheme()
	host := c.cfg.RelayHost()
	u := url.URL{Scheme: scheme, Host: host, Path: "/ws"}
	return u.String()
}

func (c *Client) Run() error {
	log.Printf("connecting to relay: %s", c.wsURL())
	log.Printf("local target: http://%s:%d", c.cfg.LocalHost, c.cfg.LocalPort)

	for {
		select {
		case <-c.done:
			return nil
		default:
		}

		err := c.connectAndServe()
		if err != nil {
			log.Printf("connection error: %v — reconnecting in %v", err, reconnectDelay)
		}

		select {
		case <-c.done:
			return nil
		case <-time.After(reconnectDelay):
		}
	}
}

func (c *Client) connectAndServe() error {
	conn, _, err := websocket.DefaultDialer.Dial(c.wsURL(), nil)
	if err != nil {
		return fmt.Errorf("dial: %w", err)
	}

	c.connMu.Lock()
	c.conn = conn
	c.connMu.Unlock()

	stopPing := make(chan struct{})
	defer func() {
		close(stopPing)
		c.connMu.Lock()
		c.conn = nil
		c.connMu.Unlock()
		conn.Close()
	}()

	conn.SetReadLimit(maxWSMessageBytes)
	// Deadline de lectura extendido por cada ping del core (señal de
	// vida aunque no haya requests) y por cada pong a los nuestros.
	// Sin esto, un core caído en silencio dejaría ReadJSON bloqueado.
	conn.SetReadDeadline(time.Now().Add(pongWait))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(pongWait))
	})
	conn.SetPingHandler(func(msg string) error {
		if err := conn.SetReadDeadline(time.Now().Add(pongWait)); err != nil {
			return err
		}
		return conn.WriteControl(websocket.PongMessage, []byte(msg), time.Now().Add(writeWait))
	})

	go c.pingLoop(conn, stopPing)

	log.Printf("websocket connected to relay, authenticating (code %s)", c.cfg.ExtractCode())
	if err := c.authenticate(conn); err != nil {
		return err
	}

	log.Println("authenticated, waiting for requests")

	for {
		select {
		case <-c.done:
			return nil
		default:
		}

		var msg protocol.Message
		if err := conn.ReadJSON(&msg); err != nil {
			return fmt.Errorf("read: %w", err)
		}

		switch msg.Type {
		case protocol.MsgRequest:
			var req protocol.RequestPayload
			if err := json.Unmarshal([]byte(msg.Payload), &req); err != nil {
				log.Printf("invalid request payload: %v", err)
				continue
			}

			select {
			case c.sem <- struct{}{}:
			case <-c.done:
				return nil
			}

			if req.Stream {
				go func() {
					defer func() { <-c.sem }()
					c.handleStreamRequest(req)
				}()
			} else {
				go func() {
					defer func() { <-c.sem }()
					c.handleRequest(req)
				}()
			}

		case protocol.MsgCancel:
			var p protocol.CancelPayload
			if err := json.Unmarshal([]byte(msg.Payload), &p); err != nil {
				log.Printf("invalid cancel payload: %v", err)
				continue
			}
			log.Printf("cancel requested for %s (client disconnected)", p.ID)
			c.cancelRequest(p.ID)

		case protocol.MsgHeartbeat:
			// gorilla/websocket handles ping/pong natively

		default:
			log.Printf("unexpected message type: %s", msg.Type)
		}
	}
}

func (c *Client) authenticate(conn *websocket.Conn) error {
	// Server token durable si está enrolado (issue #15); APIKey sólo
	// como fallback legacy para instalaciones viejas.
	payload, err := json.Marshal(protocol.AuthPayload{
		Code:     c.cfg.ExtractCode(),
		Key:      c.cfg.AuthKey(),
		ServerID: c.cfg.ServerID,
	})
	if err != nil {
		return fmt.Errorf("marshal auth: %w", err)
	}

	conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	if err := conn.WriteJSON(protocol.Message{
		Type:    protocol.MsgAuth,
		Payload: string(payload),
	}); err != nil {
		return fmt.Errorf("write auth: %w", err)
	}

	var resp protocol.Message
	if err := conn.ReadJSON(&resp); err != nil {
		return fmt.Errorf("read auth response: %w", err)
	}

	switch resp.Type {
	case protocol.MsgAuthOK:
		return nil
	case protocol.MsgError:
		return fmt.Errorf("auth rejected: %s", resp.Payload)
	default:
		return fmt.Errorf("unexpected auth response type: %s", resp.Type)
	}
}

func (c *Client) handleRequest(req protocol.RequestPayload) {
	var reqBody string
	if req.Body != nil {
		reqBody = *req.Body
	}

	ctx, _ := c.registerCancel(req.ID)
	defer c.unregisterCancel(req.ID)

	result, err := c.p.Forward(ctx, req.Method, req.Path, req.Headers, reqBody)
	if err != nil {
		if ctx.Err() != nil {
			log.Printf("request %s cancelled", req.ID)
			return
		}
		log.Printf("proxy error for %s: %v", req.ID, err)
		c.sendError(req.ID, err)
		return
	}

	payload, err := json.Marshal(protocol.ResponsePayload{
		ID:         req.ID,
		StatusCode: result.StatusCode,
		Headers:    result.Headers,
		Body:       &result.Body,
	})
	if err != nil {
		log.Printf("marshal response for %s: %v", req.ID, err)
		return
	}

	if err := c.send(protocol.Message{
		Type:    protocol.MsgResponse,
		Payload: string(payload),
	}); err != nil {
		log.Printf("send response for %s: %v", req.ID, err)
	}
}

func (c *Client) handleStreamRequest(req protocol.RequestPayload) {
	var reqBody string
	if req.Body != nil {
		reqBody = *req.Body
	}

	ctx, _ := c.registerCancel(req.ID)
	defer c.unregisterCancel(req.ID)

	ch, err := c.p.ForwardStream(ctx, req.Method, req.Path, req.Headers, reqBody)
	if err != nil {
		if ctx.Err() != nil {
			log.Printf("stream %s cancelled", req.ID)
			return
		}
		log.Printf("proxy stream error for %s: %v", req.ID, err)
		c.sendError(req.ID, err)
		return
	}

	for chunk := range ch {
		if chunk.Err != nil {
			log.Printf("stream error for %s: %v", req.ID, chunk.Err)
			break
		}

		payload, err := json.Marshal(protocol.StreamChunkPayload{
			ID:   req.ID,
			Data: chunk.Data,
		})
		if err != nil {
			continue
		}

		if err := c.send(protocol.Message{
			Type:    protocol.MsgStreamChunk,
			Payload: string(payload),
		}); err != nil {
			log.Printf("send stream chunk for %s: %v", req.ID, err)
			return
		}
	}

	if ctx.Err() != nil {
		// Cancelado por el core: el pending ya no existe allá.
		return
	}

	endPayload, _ := json.Marshal(protocol.StreamEndPayload{ID: req.ID})
	c.send(protocol.Message{
		Type:    protocol.MsgStreamEnd,
		Payload: string(endPayload),
	})
}

func (c *Client) sendError(requestID string, err error) {
	errMsg := fmt.Sprintf("proxy error: %v", err)
	payload, _ := json.Marshal(protocol.ResponsePayload{
		ID:         requestID,
		StatusCode: 502,
		Headers:    map[string]string{"content-type": "text/plain"},
		Body:       &errMsg,
	})
	c.send(protocol.Message{
		Type:    protocol.MsgResponse,
		Payload: string(payload),
	})
}

func (c *Client) Stop() {
	close(c.done)
	c.connMu.Lock()
	if c.conn != nil {
		c.conn.Close()
	}
	c.connMu.Unlock()
}
