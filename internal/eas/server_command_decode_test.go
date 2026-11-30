package eas

import "testing"

// Pins the command-decode contract behind the HTTP entry: only an empty Ping
// body is synthesized; every other empty body and invalid WBXML fails closed.
func TestDecodeEASCommand(t *testing.T) {
	ping, err := decodeEASCommand(CmdPing, nil)
	if err != nil {
		t.Fatalf("empty Ping body: %v", err)
	}
	if ping.Page != pagePing || ping.Token != tokPing {
		t.Fatalf("empty Ping body = page/token %v/%v, want Ping", ping.Page, ping.Token)
	}
	for _, tc := range []struct {
		name string
		cmd  string
		body []byte
	}{
		{"empty folderSync", CmdFolderSync, nil},
		{"empty provision", CmdProvision, []byte{}},
		{"invalid ping wbxml", CmdPing, []byte{0xff}},
		{"invalid sync wbxml", CmdSync, []byte{0x00}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := decodeEASCommand(tc.cmd, tc.body); err == nil {
				t.Fatalf("%s: decode must fail closed", tc.name)
			}
		})
	}
	validPing, err := decodeEASCommand(CmdPing, Encode(Element(pagePing, tokPing)))
	if err != nil {
		t.Fatalf("encoded WBXML ping decode: %v", err)
	}
	if validPing == nil || validPing.Page != pagePing || validPing.Token != tokPing {
		t.Fatalf("encoded WBXML ping decoded %+v", validPing)
	}
}
