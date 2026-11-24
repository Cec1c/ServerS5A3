package dnfbridge

import (
	"bytes"
	"context"
	"encoding/binary"
	"go/ast"
	"go/parser"
	"go/token"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"
	dnfguild "longheng.io/server/internal/modules/dnf/guild"
	dnfproto "longheng.io/server/internal/modules/dnf/protocol"
	"strconv"
	"strings"
	"testing"
)

func TestWave34Batch4GuildNameEncoding(t *testing.T) {
	e := newCurrentGuildNameEncoder()
	for _, name := range []string{"", "ASCII Member 42", "中文名字", "Name中42", "a\x00z", "é😀", string([]byte{0xff}), strings.Repeat("a", 70000)} {
		want, err := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte(name))
		if err != nil {
			want = []byte(name)
		}
		var w packetWriter
		e.writeDstr(&w, name)
		var expected packetWriter
		expected.writeRawDstr(want)
		if !bytes.Equal(w.buffer.Bytes(), expected.buffer.Bytes()) {
			t.Fatalf("encoding parity %q", name)
		}
	}
	var w packetWriter
	w.buffer.Grow(128)
	if n := testing.AllocsPerRun(100, func() { w.buffer.Reset(); e.writeDstr(&w, "ASCII Name") }); n != 0 {
		t.Fatalf("ASCII allocations: %v", n)
	}
}
func TestWave34Batch4GuildOnlineCount(t *testing.T) {
	s, peers, repos := guildHallFixture(t)
	reg, err := dnfguild.Load(context.Background(), repos.Settings)
	if err != nil {
		t.Fatal(err)
	}
	g, _, _ := reg.GuildForCharacter("29")
	if g == nil {
		t.Fatal("missing fixture guild")
	}
	check := func() {
		t.Helper()
		want := len(s.currentGuildOnlineChannels(g, peers[29]))
		if got := s.currentGuildOnlineCount(g, peers[29]); got != want {
			t.Fatalf("online %d != %d", got, want)
		}
	}
	check()
	for _, id := range []string{"bad", "0", "65536", "999"} {
		g.Members[id] = dnfguild.Member{AccountID: "missing"}
	}
	m := g.Members["29"]
	m.AccountID = "wrong"
	g.Members["29"] = m
	check()
	peers[30].conn = nil
	check()
	if s.currentGuildOnlineCount(nil, nil) != 0 || len(s.currentGuildOnlineChannels(&dnfguild.Guild{}, nil)) != 0 {
		t.Fatal("empty guild")
	}
}
func wave34BeforeHistoricalCodec(codec string) bool {
	normalized := strings.ToLower(strings.TrimSpace(codec))
	for _, word := range []string{"dove", "fixture", "capture", "replay", "pcap", "reference_s2c"} {
		if strings.Contains(normalized, word) {
			return true
		}
	}
	return false
}
func TestWave34Batch4HistoricalCodec(t *testing.T) {
	for _, codec := range []string{"", "current_fixed16_plain", gameUpperBodyCodecPlain, " CURRENT_FIXED16_PLAIN ", "native", " DOVE ", "fIxTuRe", "aCAPTUREb", "REPLAY", "pcap", "xReference_S2Cy"} {
		if historicalUpperBodyCodec(codec) != wave34BeforeHistoricalCodec(codec) {
			t.Fatal(codec)
		}
	}
	if n := testing.AllocsPerRun(100, func() { historicalUpperBodyCodec("current_fixed16_plain") }); n != 0 {
		t.Fatal(n)
	}
}
func TestWave34Batch4WireLoggingParity(t *testing.T) {
	t.Setenv(packetLogTimestampsEnv, "off")
	run := func(before, disabled bool) ([]byte, string, uint64) {
		logger, path := newPeerEndpointTestLogger(t)
		s := &Service{packetLog: logger}
		s.packetLogDisabled.Store(disabled)
		conn := &bufferConn{}
		session := &gameSession{conn: conn, connID: "wave34"}
		var err error
		if before {
			err = s.wave34BeforeSendUpper(session, 70, []byte{1, 2, 3}, 0, 0, false, "current_fixed16_plain")
		} else {
			err = s.sendGameUpperFixed16Transport(session, 70, []byte{1, 2, 3}, 0, 0, false, "current_fixed16_plain")
		}
		if err != nil {
			t.Fatal(err)
		}
		logText := readPeerEndpointTestLog(t, logger, path)
		_, logText, _ = strings.Cut(logText, "\n") // logger startup header is not a packet event
		return append([]byte(nil), conn.write.Bytes()...), logText, session.packetSeq
	}
	before, logBefore, seqBefore := run(true, false)
	after, logAfter, seqAfter := run(false, false)
	if !bytes.Equal(before, after) || len(after) == 0 || logBefore != logAfter || seqBefore != seqAfter {
		t.Fatalf("wire/log parity\n%s\n%s", logBefore, logAfter)
	}
	if !strings.Contains(logAfter, "game-upper-send-meta") || seqAfter != 1 {
		t.Fatal("missing enabled events")
	}
	off, logOff, seqOff := run(false, true)
	if !bytes.Equal(before, off) || logOff != "" || seqOff != 0 {
		t.Fatalf("disabled wire equal=%v seq=%d log=%q", bytes.Equal(before, off), seqOff, logOff)
	}
}

// Enforce dominance at the actual call sites: disabled logging must not even
// evaluate variadic arguments or packet names. Diagnostics are deliberately
// excluded and checked against the diagnostic classifier below.
func TestWave34Batch4WireLogCallGuards(t *testing.T) {
	calls := 0
	for _, file := range []string{"game_wire.go", "game_dispatch_legacy.go", "game_dispatch_upper.go"} {
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		var walk func(ast.Node, bool)
		walk = func(n ast.Node, guarded bool) {
			if n == nil {
				return
			}
			ast.Inspect(n, func(x ast.Node) bool {
				if x == nil {
					return false
				}
				if i, ok := x.(*ast.IfStmt); ok {
					if u, ok := i.Cond.(*ast.UnaryExpr); ok && u.Op == token.NOT {
						if c, ok := u.X.(*ast.CallExpr); ok {
							if sel, ok := c.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Load" {
								if field, ok := sel.X.(*ast.SelectorExpr); ok && field.Sel.Name == "packetLogDisabled" {
									walk(i.Body, true)
									walk(i.Else, guarded)
									return false
								}
							}
						}
					}
				}
				c, ok := x.(*ast.CallExpr)
				if !ok {
					return true
				}
				name := ""
				switch fn := c.Fun.(type) {
				case *ast.SelectorExpr:
					name = fn.Sel.Name
				case *ast.Ident:
					name = fn.Name
				}
				// Application INFO and rate-controlled unhandled reports must
				// still resolve names with packet logging disabled.
				if name == "logInfo" || name == "logUnhandledUpperPacket" || name == "logUnhandledGameCommand" {
					return false
				}
				if name == "logPacketEvent" {
					lit, ok := c.Args[0].(*ast.BasicLit)
					if !ok {
						return true
					}
					kind, _ := strconv.Unquote(lit.Value)
					if packetEventHasDiagnostic(kind) {
						t.Fatalf("diagnostic guarded: %s", kind)
					}
				}
				if name == "logPacketEvent" || name == "logGamePacket" || name == "runtimeCmdPacketName" || name == "runtimeCmdPacketKnown" || name == "upperRuntimeCmdPacketName" || name == "upperRuntimeCmdPacketKnown" {
					calls++
					if !guarded {
						t.Errorf("unguarded %s in %s", name, file)
					}
				}
				return true
			})
		}
		for _, decl := range f.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Name.Name != "logGamePacket" && fn.Name.Name != "logGameEvent" {
				walk(fn.Body, false)
			}
		}
	}
	if calls < 40 {
		t.Fatalf("guard coverage unexpectedly small: %d", calls)
	}
}

func BenchmarkWave34Batch4SendUpperLogDisabled(b *testing.B) {
	for _, before := range []bool{true, false} {
		name := "GuardAfter"
		if before {
			name = "EagerBefore"
		}
		b.Run(name, func(b *testing.B) {
			s := &Service{}
			s.packetLogDisabled.Store(true)
			conn := &bufferConn{}
			conn.write.Grow(128)
			session := &gameSession{conn: conn}
			body := []byte{1, 2, 3}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				conn.write.Reset()
				var err error
				if before {
					err = s.wave34BeforeSendUpper(session, 70, body, 0, 0, false, "current_fixed16_plain")
				} else {
					err = s.sendGameUpperFixed16Transport(session, 70, body, 0, 0, false, "current_fixed16_plain")
				}
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
func BenchmarkWave34Batch4GuildNameEncoderASCII(b *testing.B) {
	for _, before := range []bool{true, false} {
		name := "ASCIIAfter"
		if before {
			name = "EncoderBefore"
		}
		b.Run(name, func(b *testing.B) {
			e := newCurrentGuildNameEncoder()
			e.source = make([]byte, 64)
			var w packetWriter
			w.buffer.Grow(128)
			name := "ASCII Guild Member"
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				w.buffer.Reset()
				if before {
					e.source = e.source[:len(name)]
					copy(e.source, name)
					encoded, _, err := transform.Append(e.encoder, e.scratch[:0], e.source)
					if err != nil {
						b.Fatal(err)
					}
					e.scratch = encoded
					w.writeRawDstr(encoded)
				} else {
					e.writeDstr(&w, name)
				}
			}
		})
	}
}

var wave34CodecSink bool

func BenchmarkWave34Batch4HistoricalUpperBodyCodec(b *testing.B) {
	b.Run("Before", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			wave34CodecSink = wave34BeforeHistoricalCodec("current_fixed16_plain")
		}
	})
	b.Run("After", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			wave34CodecSink = historicalUpperBodyCodec("current_fixed16_plain")
		}
	})
}

// Frozen pre-change sender: same fixture, wire and logger; only the new call
// site guards differ. This also verifies enabled event field/order parity.
func (s *Service) wave34BeforeSendUpper(session *gameSession, msgID uint16, body []byte, classification byte, marker uint32, bodyEncoded bool, bodyCodec string) error {
	// 诊断开关必须在落发包日志**之前**生效，否则 packet_log.txt 会留下一条
	// 客户端其实没收到的 SEND 行（见 upper_send_filter.go）。
	if s.suppressUpperSend(session, classification, msgID, dnfproto.GameServerUpperHeaderSize16+len(body)) {
		return nil
	}
	if historicalUpperBodyCodec(bodyCodec) {
		s.logGameEvent(session, "game-upper-historical-body-blocked",
			"msg_id", msgID,
			"classification", classification,
			"body_len", len(body),
			"body_codec", bodyCodec,
			"reason", "captured_or_dove_derived_body_is_not_a_production_packet_source")
		return nil
	}
	const headerSize = dnfproto.GameServerUpperHeaderSize16
	if bodyCodec == "" {
		bodyCodec = "current_fixed16_plain"
	}
	packet := make([]byte, headerSize+len(body))
	packet[0] = classification
	binary.LittleEndian.PutUint16(packet[1:3], msgID)
	binary.LittleEndian.PutUint32(packet[3:7], uint32(len(packet)))
	binary.LittleEndian.PutUint32(packet[7:11], marker)
	// MCP/IDA sub_2261CB0: 16 字节 upper 头的第 15 偏移低位才是 zlib/保护层展开标志。
	// 这里仍保留 header[7..10] 的历史 marker 日志字段，但真实触发客户端展开必须写 packet[15]。
	packet[15] = byte(marker)
	copy(packet[headerSize:], body)
	runtimeName := upperRuntimeCmdPacketName(msgID, classification)
	runtimeKnown := upperRuntimeCmdPacketKnown(msgID, classification)
	s.logPacketEvent("game-upper-send-meta",
		"conn_id", session.connID,
		"channel_id", session.channel.ID,
		"msg_id", msgID,
		"runtime_cmd_name", runtimeName,
		"runtime_cmd_known", runtimeKnown,
		"classification", classification,
		"sequence", 0,
		"header_size", headerSize,
		"header_marker", marker,
		"plain_body_len", len(body),
		"body_len", len(body),
		"body_encoded", bodyEncoded,
		"body_codec", bodyCodec,
		"packet_len", len(packet))
	s.logGamePacket(session, "SEND", "game-upper", packet,
		"msg_id", msgID,
		"runtime_cmd_name", runtimeName,
		"runtime_cmd_known", runtimeKnown,
		"classification", classification,
		"header_seq", 0,
		"header_size", headerSize,
		"header_marker", marker,
		"plain_body_len", len(body),
		"body_len", len(body),
		"body_encoded", bodyEncoded,
		"body_codec", bodyCodec)
	return s.writeGameUpperPacket(session, packet)
}
