// Package mcpinbox — MCP-фасад inbox-протокола: сторонние
// агенты/оркестраторы работают с межпроектным inbox через стандартные
// MCP-инструменты поверх stdio JSON-RPC 2.0. Файловый протокол не
// меняется: сервер сам пишет файлы и потому обязан проходить
// inbox.Validate/TransitionChecks (хук-гейт ловит Edit/Write агента, но
// не сторонний процесс — bookworm-pilot).
//
// Транспорт: MCP stdio по спецификации — newline-delimited JSON;
// Content-Length-кадры (LSP-конвенция) принимаются для совместимости
// (/: до 2026-11-27 только кадры — spec-клиенты висли
// в CONNECT_TIMEOUT). Ответ — в фрейминге запроса. Без внешних
// зависимостей.
package mcpinbox

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
)

// protocolVersion — совместимая с клиентами версия MCP.
const protocolVersion = "2024-11-05"

// Server — MCP-сервер inbox'а одного проекта.
type Server struct {
	cfg     *tconfig.Config
	ownDir  string // корень своего проекта (cwd запуска)
	ownName string // каноническое имя проекта в реестре
}

// New создаёт сервер для проекта ownDir; ownName — каноническое имя из
// реестра (пустое — cwd не в реестре, send недоступен).
func New(cfg *tconfig.Config, ownDir, ownName string) *Server {
	return &Server{cfg: cfg, ownDir: ownDir, ownName: ownName}
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Serve читает сообщения из r и пишет ответы в w до EOF. Ответ — в
// фрейминге запроса.
func (s *Server) Serve(r io.Reader, w io.Writer) error {
	br := bufio.NewReader(r)
	for {
		body, framed, err := readMessage(br)
		if err != nil {
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				return nil
			}
			return err
		}
		var req rpcRequest
		if json.Unmarshal(body, &req) != nil {
			continue // битый кадр — пропускаем, MCP не предусматривает batch-error
		}
		resp, answer := s.dispatch(req)
		if !answer { // notification — без ответа
			continue
		}
		if err := writeMessage(w, resp, framed); err != nil {
			return err
		}
	}
}

func (s *Server) dispatch(req rpcRequest) (rpcResponse, bool) {
	resp := rpcResponse{JSONRPC: "2.0", ID: req.ID}
	switch req.Method {
	case "initialize":
		resp.Result = map[string]any{
			"protocolVersion": protocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "godpack-inbox", "version": "1.0.0"},
		}
	case "notifications/initialized", "notifications/cancelled":
		return resp, false
	case "ping":
		resp.Result = map[string]any{}
	case "tools/list":
		resp.Result = map[string]any{"tools": toolDescriptors()}
	case "tools/call":
		result, callErr := s.callTool(req.Params)
		if callErr != nil {
			resp.Error = &rpcError{Code: -32602, Message: callErr.Error()}
		} else {
			resp.Result = result
		}
	default:
		resp.Error = &rpcError{Code: -32601, Message: "method not found: " + req.Method}
	}
	return resp, true
}

// --- фрейминг: newline-JSON (спецификация MCP stdio) И
// Content-Length-кадры (LSP-конвенция, для существующих клиентов) ---

// readMessage читает очередное сообщение: если следующий байт '{' —
// newline-delimited JSON (спецификация MCP), иначе — Content-Length
// кадр. Возвращает тело и признак кадрового режима (ответ тем же).
func readMessage(br *bufio.Reader) ([]byte, bool, error) {
	for {
		b, err := br.Peek(1)
		if err != nil {
			return nil, false, err
		}
		if b[0] == '{' {
			line, err := br.ReadBytes('\n')
			if err != nil && !(err == io.EOF && len(line) > 0) {
				return nil, false, err
			}
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) == 0 {
				continue
			}
			return trimmed, false, nil
		}
		// Пустая строка перед кадром (некоторые клиенты) — пропускаем,
		// не путая с разделителем заголовков внутри readFrame.
		if b[0] == '\r' || b[0] == '\n' {
			if _, err := br.ReadBytes('\n'); err != nil {
				return nil, false, err
			}
			continue
		}
		body, err := readFrame(br)
		return body, true, err
	}
}

func readFrame(br *bufio.Reader) ([]byte, error) {
	length := -1
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		k, v, ok := strings.Cut(line, ":")
		if ok && strings.EqualFold(strings.TrimSpace(k), "Content-Length") {
			n, err := strconv.Atoi(strings.TrimSpace(v))
			if err != nil || n < 0 || n > 8<<20 {
				return nil, fmt.Errorf("mcpinbox: неверный Content-Length %q", v)
			}
			length = n
		}
	}
	if length < 0 {
		return nil, fmt.Errorf("mcpinbox: кадр без Content-Length")
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(br, body); err != nil {
		return nil, err
	}
	return body, nil
}

// writeMessage — ответ в фрейминге запроса: кадр для кадрового,
// строка JSON + \n для newline-режима.
func writeMessage(w io.Writer, resp rpcResponse, framed bool) error {
	data, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	if !framed {
		_, err = w.Write(append(data, '\n'))
		return err
	}
	if _, err := fmt.Fprintf(w, "Content-Length: %d\r\n\r\n", len(data)); err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}
