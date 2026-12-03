package network

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
)

type AutoHttpsConn struct {
	net.Conn

	firstBuf   []byte
	bufStart   int
	firstErr   error
	redirected bool

	readRequestOnce sync.Once
}

func NewAutoHttpsConn(conn net.Conn) net.Conn {
	return &AutoHttpsConn{
		Conn: conn,
	}
}

func safeRedirectHost(host string) bool {
	host = strings.TrimSpace(host)
	if host == "" {
		return false
	}
	for i := 0; i < len(host); i++ {
		ch := host[i]
		if ch <= 0x20 || ch == 0x7f || ch == '/' || ch == '\\' || ch == '@' || ch == '?' || ch == '#' {
			return false
		}
	}
	return true
}

func safeRedirectURI(uri string) bool {
	if !strings.HasPrefix(uri, "/") || strings.HasPrefix(uri, "//") || strings.HasPrefix(uri, "/\\") {
		return false
	}
	return !strings.ContainsAny(uri, "\r\n")
}

func (c *AutoHttpsConn) readRequest() bool {
	buf := make([]byte, 2048)
	n, err := c.Conn.Read(buf)
	if n > 0 {
		c.firstBuf = buf[:n]
	}
	if err != nil {
		c.firstErr = err
		if n == 0 {
			return false
		}
	}
	reader := bytes.NewReader(c.firstBuf)
	bufReader := bufio.NewReader(reader)
	request, reqErr := http.ReadRequest(bufReader)
	if reqErr != nil {
		return false
	}
	resp := http.Response{
		ProtoMajor: 1,
		ProtoMinor: 1,
		Header:     http.Header{},
		Close:      true,
	}
	if safeRedirectHost(request.Host) && safeRedirectURI(request.RequestURI) {
		resp.StatusCode = http.StatusTemporaryRedirect
		location := fmt.Sprintf("https://%s%s", strings.TrimSpace(request.Host), request.RequestURI)
		resp.Header.Set("Location", location)
	} else {
		resp.StatusCode = http.StatusBadRequest
	}
	_ = resp.Write(c.Conn)
	_ = c.Close()
	c.firstBuf = nil
	c.firstErr = nil
	c.redirected = true
	return true
}

func (c *AutoHttpsConn) Read(buf []byte) (int, error) {
	c.readRequestOnce.Do(func() {
		c.readRequest()
	})

	if c.redirected {
		return 0, io.EOF
	}

	if c.firstBuf != nil {
		n := copy(buf, c.firstBuf[c.bufStart:])
		c.bufStart += n
		if c.bufStart >= len(c.firstBuf) {
			c.firstBuf = nil
			if c.firstErr != nil {
				err := c.firstErr
				c.firstErr = nil
				return n, err
			}
		}
		return n, nil
	}

	if c.firstErr != nil {
		err := c.firstErr
		c.firstErr = nil
		return 0, err
	}

	return c.Conn.Read(buf)
}
