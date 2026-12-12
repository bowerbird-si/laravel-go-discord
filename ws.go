package discord

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	wsAcceptGUID          = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
	maxIntermediateFrames = 8
)

// GatewayTransportOption configures [WebSocketGatewayTransport].
type GatewayTransportOption func(*WebSocketGatewayTransport)

// WithGatewayTimeout sets the overall deadline for a single gateway identify
// handshake. Non-positive values are ignored.
func WithGatewayTimeout(d time.Duration) GatewayTransportOption {
	return func(t *WebSocketGatewayTransport) {
		if d > 0 {
			t.timeout = d
		}
	}
}

// WithGatewayConnectTimeout sets the TCP and TLS handshake timeout for the
// gateway connection. Non-positive values are ignored.
func WithGatewayConnectTimeout(d time.Duration) GatewayTransportOption {
	return func(t *WebSocketGatewayTransport) {
		if d > 0 {
			t.connectTimeout = d
		}
	}
}

// WithGatewayTLSConfig sets a custom TLS configuration (for example, trusting
// a local test CA). The config is cloned and always enforces at least TLS 1.2.
func WithGatewayTLSConfig(cfg *tls.Config) GatewayTransportOption {
	return func(t *WebSocketGatewayTransport) {
		if cfg != nil {
			cloned := cfg.Clone()
			if cloned.MinVersion < tls.VersionTLS12 {
				cloned.MinVersion = tls.VersionTLS12
			}
			t.tlsConfig = cloned
		}
	}
}

// WebSocketGatewayTransport is a minimal, zero-logging, pure-stdlib RFC 6455
// WebSocket client implementing [GatewayTransport] for Discord Gateway v10
// bot identification (`Hello -> Identify -> READY`).
//
// It never logs outbound or inbound frames, never echoes close reason strings,
// wipes masked Identify buffers with clear(...) immediately after writing,
// rejects 3xx upgrade redirects and unsolicited extensions/subprotocols,
// rejects non-minimal RFC 6455 frame length encodings, RSV bits, and masked
// server frames, enforces 64 KiB frame bounds, and services OP 1 heartbeats.
type WebSocketGatewayTransport struct {
	timeout        time.Duration
	connectTimeout time.Duration
	tlsConfig      *tls.Config
}

// NewWebSocketGatewayTransport constructs a hardened [WebSocketGatewayTransport].
func NewWebSocketGatewayTransport(opts ...GatewayTransportOption) *WebSocketGatewayTransport {
	t := &WebSocketGatewayTransport{
		timeout:        DefaultTimeout,
		connectTimeout: DefaultConnectTimeout,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(t)
		}
	}
	return t
}

// IdentifyHandshake performs the Discord Gateway v10 Hello -> Identify -> READY
// exchange against endpoint.
func (t *WebSocketGatewayTransport) IdentifyHandshake(
	ctx context.Context,
	endpoint GatewayEndpoint,
	identifyPayload []byte,
) (GatewayExchange, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	validated, err := ParseGatewayEndpoint(endpoint.URI())
	if err != nil {
		return GatewayExchange{}, &CommunicationError{Message: "invalid Discord gateway URL"}
	}

	connectURI := validated.V10ConnectURI()
	u, err := url.Parse(connectURI)
	if err != nil {
		return GatewayExchange{}, &CommunicationError{Message: "invalid Discord gateway URL"}
	}
	var secure bool
	switch strings.ToLower(u.Scheme) {
	case "wss":
		secure = true
	case "ws":
		if !validated.IsLoopbackWS() {
			return GatewayExchange{}, &CommunicationError{Message: "disallowed Discord gateway scheme"}
		}
		secure = false
	default:
		return GatewayExchange{}, &CommunicationError{Message: "disallowed Discord gateway scheme"}
	}

	host := u.Hostname()
	if host == "" {
		return GatewayExchange{}, &CommunicationError{Message: "gateway URL missing host"}
	}
	port, _, err := parsePortForScheme(u.Port(), strings.ToLower(u.Scheme))
	if err != nil || port == 0 {
		return GatewayExchange{}, &CommunicationError{Message: "gateway URL missing port"}
	}

	opTimeout := t.timeout
	if opTimeout <= 0 {
		opTimeout = DefaultTimeout
	}
	opCtx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()

	connTimeout := t.connectTimeout
	if connTimeout <= 0 {
		connTimeout = DefaultConnectTimeout
	}
	dialCtx, dialCancel := context.WithTimeout(opCtx, connTimeout)
	defer dialCancel()

	dialer := &net.Dialer{Timeout: connTimeout}
	addr := net.JoinHostPort(host, strconv.Itoa(int(port)))
	rawConn, err := dialer.DialContext(dialCtx, "tcp", addr)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || isNetTimeout(err) {
			return GatewayExchange{}, &CommunicationError{Message: "gateway TCP connect timed out"}
		}
		return GatewayExchange{}, &CommunicationError{Message: "connection to Discord gateway failed"}
	}

	var conn net.Conn = rawConn
	if secure {
		var tlsCfg *tls.Config
		if t.tlsConfig != nil {
			tlsCfg = t.tlsConfig.Clone()
			if tlsCfg.MinVersion < tls.VersionTLS12 {
				tlsCfg.MinVersion = tls.VersionTLS12
			}
			if tlsCfg.ServerName == "" {
				tlsCfg.ServerName = host
			}
		} else {
			tlsCfg = &tls.Config{
				MinVersion: tls.VersionTLS12,
				ServerName: host,
			}
		}
		tlsConn := tls.Client(rawConn, tlsCfg)
		if err := tlsConn.HandshakeContext(dialCtx); err != nil {
			_ = rawConn.Close()
			if errors.Is(err, context.DeadlineExceeded) || isNetTimeout(err) {
				return GatewayExchange{}, &CommunicationError{Message: "gateway TLS handshake timed out"}
			}
			return GatewayExchange{}, &CommunicationError{Message: "gateway TLS handshake failed"}
		}
		conn = tlsConn
	}

	var closeOnce sync.Once
	closeConn := func() {
		closeOnce.Do(func() {
			_ = conn.Close()
		})
	}
	defer closeConn()

	br := bufio.NewReaderSize(conn, 4096)
	var (
		writeMu  sync.Mutex
		canceled bool
	)

	stopCancel := context.AfterFunc(opCtx, func() {
		writeMu.Lock()
		canceled = true
		_ = conn.SetDeadline(time.Now())
		closeConn()
		writeMu.Unlock()
	})
	defer stopCancel()

	if deadline, ok := opCtx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}

	if err := performHTTPUpgrade(br, conn, u, host, port, secure); err != nil {
		return GatewayExchange{}, mapGatewayIOError(ctx, opCtx, err)
	}
	if err := opCtx.Err(); err != nil {
		return GatewayExchange{}, mapGatewayIOError(ctx, opCtx, err)
	}

	// Step 1: Read OP 10 Hello and validate heartbeat_interval BEFORE sending credentials.
	helloFrame, err := readNextTextFrame(br, conn, &writeMu)
	if err != nil {
		return GatewayExchange{}, mapGatewayIOError(ctx, opCtx, err)
	}
	if err := opCtx.Err(); err != nil {
		return GatewayExchange{}, mapGatewayIOError(ctx, opCtx, err)
	}

	heartbeatInterval, helloErr := ParseGatewayHello(helloFrame, BotToken{})
	if helloErr != nil {
		writeMu.Lock()
		if !canceled && opCtx.Err() == nil {
			_ = writeMaskedCloseLocked(conn, 1000)
		}
		writeMu.Unlock()
		return GatewayExchange{
			HelloFrame:  helloFrame,
			HasResponse: false,
		}, nil
	}

	// Build masked OP 2 Identify frame before acquiring writeMu so cancellation
	// during mask generation is observed synchronously inside writeMu prior to
	// any bytes being written to the socket.
	identFrame, buildErr := buildMaskedFrame(0x1, identifyPayload)
	if buildErr != nil {
		return GatewayExchange{}, mapGatewayIOError(ctx, opCtx, buildErr)
	}
	defer clear(identFrame[:cap(identFrame)])

	// Step 2: Synchronously verify non-cancellation under writeMu and write OP 2 Identify.
	writeMu.Lock()
	if canceled || opCtx.Err() != nil {
		writeMu.Unlock()
		return GatewayExchange{}, mapGatewayIOError(ctx, opCtx, opCtx.Err())
	}
	var writeErr error
	if _, err := conn.Write(identFrame); err != nil {
		writeErr = &CommunicationError{Message: "connection to Discord gateway failed"}
	}
	writeMu.Unlock()
	if writeErr != nil {
		return GatewayExchange{}, mapGatewayIOError(ctx, opCtx, writeErr)
	}
	// requests and periodic heartbeat ticks until opCtx expires.
	type frameResult struct {
		text string
		err  error
	}
	framesCh := make(chan frameResult, 1)
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		for {
			text, rerr := readNextTextFrame(br, conn, &writeMu)
			select {
			case framesCh <- frameResult{text: text, err: rerr}:
			case <-opCtx.Done():
				return
			}
			if rerr != nil {
				return
			}
		}
	}()

	stopReader := func() {
		cancel()
		closeConn()
		<-readerDone
	}

	ticker := time.NewTicker(heartbeatInterval)
	defer ticker.Stop()

	var (
		hasSeq                 bool
		lastSeq                uint64
		peerIntermediateFrames int
	)

	for {
		select {
		case <-opCtx.Done():
			stopReader()
			return GatewayExchange{}, mapGatewayIOError(ctx, opCtx, opCtx.Err())

		case <-ticker.C:
			// Local periodic heartbeat ticks do not consume the peer's intermediate frame allowance.
			writeMu.Lock()
			hbErr := writeHeartbeatLocked(conn, hasSeq, lastSeq)
			writeMu.Unlock()
			if hbErr != nil {
				stopReader()
				return GatewayExchange{}, mapGatewayIOError(ctx, opCtx, hbErr)
			}

		case res := <-framesCh:
			if res.err != nil {
				stopReader()
				return GatewayExchange{}, mapGatewayIOError(ctx, opCtx, res.err)
			}

			var obj map[string]json.RawMessage
			if json.Unmarshal([]byte(res.text), &obj) == nil {
				if rawS, ok := obj["s"]; ok {
					if seq, ok := parseStrictInt64(rawS); ok && seq >= 0 {
						lastSeq = uint64(seq)
						hasSeq = true
					}
				}
				if op, ok := parseStrictInt64(obj["op"]); ok {
					if op == 1 {
						peerIntermediateFrames++
						if peerIntermediateFrames > maxIntermediateFrames {
							writeMu.Lock()
							_ = writeMaskedCloseLocked(conn, 1000)
							writeMu.Unlock()
							stopReader()
							return GatewayExchange{}, &CommunicationError{Message: "gateway sent too many control frames before replying"}
						}
						writeMu.Lock()
						hbErr := writeHeartbeatLocked(conn, hasSeq, lastSeq)
						writeMu.Unlock()
						if hbErr != nil {
							stopReader()
							return GatewayExchange{}, mapGatewayIOError(ctx, opCtx, hbErr)
						}
						continue
					}
					if op == 11 {
						peerIntermediateFrames++
						if peerIntermediateFrames > maxIntermediateFrames {
							writeMu.Lock()
							_ = writeMaskedCloseLocked(conn, 1000)
							writeMu.Unlock()
							stopReader()
							return GatewayExchange{}, &CommunicationError{Message: "gateway sent too many control frames before replying"}
						}
						continue
					}
				}
			}

			writeMu.Lock()
			_ = writeMaskedCloseLocked(conn, 1000)
			writeMu.Unlock()
			stopReader()
			return GatewayExchange{
				HelloFrame:    helloFrame,
				ResponseFrame: res.text,
				HasResponse:   true,
			}, nil
		}
	}
}

func performHTTPUpgrade(br *bufio.Reader, w io.Writer, u *url.URL, host string, port uint16, secure bool) error {
	var keyRaw [16]byte
	if _, err := rand.Read(keyRaw[:]); err != nil {
		return &CommunicationError{Message: "Discord gateway WebSocket error"}
	}
	wsKey := base64.StdEncoding.EncodeToString(keyRaw[:])

	defaultPort := uint16(80)
	if secure {
		defaultPort = 443
	}
	hostHeader := formatHostPort(host, port, port != defaultPort, defaultPort)

	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	target := path
	if u.RawQuery != "" {
		target += "?" + u.RawQuery
	}
	if strings.ContainsAny(target, "\r\n") || strings.ContainsAny(hostHeader, "\r\n") {
		return &CommunicationError{Message: "invalid Discord gateway URL"}
	}

	req := fmt.Sprintf(
		"GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n",
		target, hostHeader, wsKey,
	)
	if _, err := io.WriteString(w, req); err != nil {
		return &CommunicationError{Message: "connection to Discord gateway failed"}
	}
	headerBytes, err := readHTTPHeaderBlock(br)
	if err != nil {
		return err
	}
	return validateHTTPUpgradeResponse(headerBytes, wsKey)
}

func readHTTPHeaderBlock(r io.Reader) ([]byte, error) {
	buf := make([]byte, 0, 512)
	var b [1]byte
	for len(buf) < MaxHandshakeHeaderBytes {
		n, err := r.Read(b[:])
		if n > 0 {
			buf = append(buf, b[0])
			if bytes.HasSuffix(buf, []byte("\r\n\r\n")) {
				return buf, nil
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil, &CommunicationError{Message: "Discord gateway closed the connection before replying"}
			}
			return nil, err
		}
	}
	return nil, &CommunicationError{Message: "gateway frame exceeded size limit"}
}

func validateHTTPUpgradeResponse(headerBytes []byte, wsKey string) error {
	if len(headerBytes) > MaxHandshakeHeaderBytes || !utf8.Valid(headerBytes) || !bytes.HasSuffix(headerBytes, []byte("\r\n\r\n")) {
		return &CommunicationError{Message: "Discord gateway WebSocket error"}
	}
	trimmed := bytes.TrimSuffix(headerBytes, []byte("\r\n\r\n"))
	lines := strings.Split(string(trimmed), "\r\n")
	if len(lines) == 0 {
		return &CommunicationError{Message: "Discord gateway WebSocket error"}
	}

	statusCode, err := parseHTTPUpgradeStatus(lines[0])
	if err != nil {
		return err
	}
	if statusCode >= 300 && statusCode < 400 {
		return &CommunicationError{Message: "unexpected gateway redirect rejected"}
	}
	if statusCode != 101 {
		return &CommunicationError{Message: "Discord gateway WebSocket error"}
	}

	var (
		hasUpgrade    bool
		hasConnection bool
		acceptSeen    bool
		acceptValue   string
	)
	for _, line := range lines[1:] {
		if line == "" {
			return &CommunicationError{Message: "Discord gateway WebSocket error"}
		}
		name, rawValue, ok := strings.Cut(line, ":")
		if !ok || !isHTTPToken(name) || !isValidHTTPFieldValue(rawValue) {
			return &CommunicationError{Message: "Discord gateway WebSocket error"}
		}
		value := strings.Trim(rawValue, " \t")
		switch asciiLower(name) {
		case "sec-websocket-extensions", "sec-websocket-protocol":
			// Client offered no extensions or subprotocols; reject unsolicited selections (RFC 6455 §4.1).
			return &CommunicationError{Message: "Discord gateway WebSocket error"}
		case "upgrade":
			if asciiEqualFold(value, "websocket") {
				hasUpgrade = true
			}
		case "connection":
			for _, tok := range strings.Split(value, ",") {
				if asciiEqualFold(strings.Trim(tok, " \t"), "upgrade") {
					hasConnection = true
					break
				}
			}
		case "sec-websocket-accept":
			if acceptSeen {
				return &CommunicationError{Message: "Discord gateway WebSocket error"}
			}
			acceptSeen = true
			acceptValue = value
		}
	}

	sum := sha1.Sum([]byte(wsKey + wsAcceptGUID))
	expectedAccept := base64.StdEncoding.EncodeToString(sum[:])
	if !hasUpgrade || !hasConnection || !acceptSeen || acceptValue != expectedAccept {
		return &CommunicationError{Message: "Discord gateway WebSocket error"}
	}
	return nil
}

func parseHTTPUpgradeStatus(statusLine string) (int, error) {
	if !isValidHTTPFieldValue(statusLine) {
		return 0, &CommunicationError{Message: "Discord gateway WebSocket error"}
	}
	version, rest, ok := strings.Cut(statusLine, " ")
	if !ok || (version != "HTTP/1.1" && version != "HTTP/1.0") {
		return 0, &CommunicationError{Message: "Discord gateway WebSocket error"}
	}
	codeStr, _, hasSpace := strings.Cut(rest, " ")
	if !hasSpace || len(codeStr) != 3 || !allASCIIDigits(codeStr) {
		return 0, &CommunicationError{Message: "Discord gateway WebSocket error"}
	}
	code, err := strconv.Atoi(codeStr)
	if err != nil || code < 100 || code > 999 {
		return 0, &CommunicationError{Message: "Discord gateway WebSocket error"}
	}
	return code, nil
}

func asciiLower(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := range len(s) {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		b.WriteByte(c)
	}
	return b.String()
}

func asciiEqualFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range len(a) {
		ca, cb := a[i], b[i]
		if ca >= 0x80 || cb >= 0x80 {
			return false
		}
		if ca >= 'A' && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if cb >= 'A' && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}
func isHTTPToken(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		b := s[i]
		if (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') {
			continue
		}
		switch b {
		case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
			continue
		default:
			return false
		}
	}
	return true
}

func isValidHTTPFieldValue(s string) bool {
	for i := range len(s) {
		b := s[i]
		if (b < 0x20 && b != '\t') || b == 0x7F {
			return false
		}
	}
	return true
}

func readNextTextFrame(br io.Reader, w io.Writer, writeMu *sync.Mutex) (string, error) {
	var (
		msgBuf        []byte
		inTextMessage bool
		controlCount  int
	)

	for {
		fin, opcode, payload, err := readRawFrame(br)
		if err != nil {
			return "", err
		}
		switch opcode {
		case 0x1: // Text
			if inTextMessage {
				return "", &CommunicationError{Message: "Discord gateway WebSocket error"}
			}
			if len(payload) > MaxGatewayFrameBytes {
				return "", &CommunicationError{Message: "gateway frame exceeded size limit"}
			}
			msgBuf = append(msgBuf, payload...)
			if fin {
				if !utf8.Valid(msgBuf) {
					return "", &CommunicationError{Message: "Discord gateway WebSocket error"}
				}
				return string(msgBuf), nil
			}
			inTextMessage = true

		case 0x0: // Continuation
			if !inTextMessage {
				return "", &CommunicationError{Message: "Discord gateway WebSocket error"}
			}
			if len(msgBuf)+len(payload) > MaxGatewayFrameBytes {
				return "", &CommunicationError{Message: "gateway frame exceeded size limit"}
			}
			msgBuf = append(msgBuf, payload...)
			if fin {
				if !utf8.Valid(msgBuf) {
					return "", &CommunicationError{Message: "Discord gateway WebSocket error"}
				}
				return string(msgBuf), nil
			}

		case 0x9: // Ping
			controlCount++
			if !fin || len(payload) > 125 || controlCount > maxIntermediateFrames {
				return "", &CommunicationError{Message: "gateway sent too many control frames before replying"}
			}
			if w != nil {
				if writeMu != nil {
					writeMu.Lock()
				}
				werr := writeMaskedFrameLocked(w, 0xA, payload)
				if writeMu != nil {
					writeMu.Unlock()
				}
				if werr != nil {
					return "", werr
				}
			}

		case 0xA: // Pong
			controlCount++
			if !fin || len(payload) > 125 || controlCount > maxIntermediateFrames {
				return "", &CommunicationError{Message: "gateway sent too many control frames before replying"}
			}

		case 0x8: // Close: extract only the 2-byte close code, NEVER untrusted close reason text
			if !fin || len(payload) > 125 || len(payload) == 1 {
				return "", &CommunicationError{Message: "Discord gateway WebSocket error"}
			}
			if len(payload) >= 2 {
				code := binary.BigEndian.Uint16(payload[:2])
				return "", &GatewayError{
					Message:      fmt.Sprintf("gateway closed connection with code %d", code),
					CloseCode:    code,
					HasCloseCode: true,
				}
			}
			return "", &GatewayError{Message: "gateway closed connection before READY"}

		default:
			return "", &CommunicationError{Message: "Discord gateway sent an unexpected non-text frame"}
		}
	}
}

func readRawFrame(r io.Reader) (fin bool, opcode byte, payload []byte, err error) {
	var hdr [2]byte
	if _, err = io.ReadFull(r, hdr[:]); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return false, 0, nil, &CommunicationError{Message: "Discord gateway closed the connection before replying"}
		}
		return false, 0, nil, err
	}

	fin = (hdr[0] & 0x80) != 0
	rsv := hdr[0] & 0x70
	opcode = hdr[0] & 0x0F
	masked := (hdr[1] & 0x80) != 0
	lenCode := hdr[1] & 0x7F

	// Reject reserved bits or masked server->client frames (RFC 6455 §5.1/5.2).
	if rsv != 0 || masked {
		return false, 0, nil, &CommunicationError{Message: "Discord gateway WebSocket error"}
	}

	var payloadLen int
	switch {
	case lenCode <= 125:
		payloadLen = int(lenCode)
	case lenCode == 126:
		var ext [2]byte
		if _, err = io.ReadFull(r, ext[:]); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return false, 0, nil, &CommunicationError{Message: "Discord gateway closed the connection before replying"}
			}
			return false, 0, nil, err
		}
		rawLen := binary.BigEndian.Uint16(ext[:])
		// RFC 6455 §5.2 requires minimal-length encoding.
		if rawLen < 126 {
			return false, 0, nil, &CommunicationError{Message: "Discord gateway WebSocket error"}
		}
		payloadLen = int(rawLen)
	case lenCode == 127:
		var ext [8]byte
		if _, err = io.ReadFull(r, ext[:]); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return false, 0, nil, &CommunicationError{Message: "Discord gateway closed the connection before replying"}
			}
			return false, 0, nil, err
		}
		rawLen := binary.BigEndian.Uint64(ext[:])
		// RFC 6455 §5.2: MSB must be 0 and length must exceed 65535.
		if (rawLen&(uint64(1)<<63)) != 0 || rawLen <= 65535 {
			return false, 0, nil, &CommunicationError{Message: "Discord gateway WebSocket error"}
		}
		if rawLen > uint64(MaxGatewayFrameBytes) {
			return false, 0, nil, &CommunicationError{Message: "gateway frame exceeded size limit"}
		}
		payloadLen = int(rawLen)
	}

	if payloadLen > MaxGatewayFrameBytes {
		return false, 0, nil, &CommunicationError{Message: "gateway frame exceeded size limit"}
	}

	if payloadLen > 0 {
		payload = make([]byte, payloadLen)
		if _, err = io.ReadFull(r, payload); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return false, 0, nil, &CommunicationError{Message: "Discord gateway closed the connection before replying"}
			}
			return false, 0, nil, err
		}
	}
	return fin, opcode, payload, nil
}

func buildMaskedFrame(opcode byte, payload []byte) ([]byte, error) {
	var mask [4]byte
	if _, err := rand.Read(mask[:]); err != nil {
		return nil, &CommunicationError{Message: "Discord gateway WebSocket error"}
	}
	defer clear(mask[:])

	frame := make([]byte, 0, 14+len(payload))
	frame = append(frame, 0x80|(opcode&0x0F))
	n := len(payload)
	switch {
	case n <= 125:
		frame = append(frame, 0x80|byte(n))
	case n <= 65535:
		frame = append(frame, 0x80|126)
		var ext [2]byte
		binary.BigEndian.PutUint16(ext[:], uint16(n))
		frame = append(frame, ext[:]...)
	default:
		frame = append(frame, 0x80|127)
		var ext [8]byte
		binary.BigEndian.PutUint64(ext[:], uint64(n))
		frame = append(frame, ext[:]...)
	}
	frame = append(frame, mask[:]...)
	for i, b := range payload {
		frame = append(frame, b^mask[i&3])
	}
	return frame, nil
}

func writeMaskedFrameLocked(w io.Writer, opcode byte, payload []byte) error {
	frame, err := buildMaskedFrame(opcode, payload)
	if err != nil {
		return err
	}
	defer clear(frame[:cap(frame)])
	if _, err := w.Write(frame); err != nil {
		return &CommunicationError{Message: "connection to Discord gateway failed"}
	}
	return nil
}
func writeMaskedCloseLocked(w io.Writer, code uint16) error {
	var buf [2]byte
	binary.BigEndian.PutUint16(buf[:], code)
	return writeMaskedFrameLocked(w, 0x8, buf[:])
}

func writeHeartbeatLocked(w io.Writer, hasSeq bool, seq uint64) error {
	var payload string
	if hasSeq {
		payload = fmt.Sprintf(`{"op":1,"d":%d}`, seq)
	} else {
		payload = `{"op":1,"d":null}`
	}
	return writeMaskedFrameLocked(w, 0x1, []byte(payload))
}

func mapGatewayIOError(callerCtx, opCtx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(callerCtx.Err(), context.Canceled) {
		return &CommunicationError{Message: "gateway identify canceled"}
	}
	var gwErr *GatewayError
	if errors.As(err, &gwErr) {
		return gwErr
	}
	var commErr *CommunicationError
	if errors.As(err, &commErr) {
		return commErr
	}
	if errors.Is(opCtx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) || isNetTimeout(err) {
		return &CommunicationError{Message: "gateway identify timed out"}
	}
	return &CommunicationError{Message: "Discord gateway closed the connection before replying"}
}

func isNetTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}
