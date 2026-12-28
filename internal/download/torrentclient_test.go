package download

import (
	"testing"

	"github.com/JeremiahM37/librarr/internal/config"
)

func TestSelectTorrentClient_NoTypedNil(t *testing.T) {
	if tc := SelectTorrentClient(nil, nil, nil, nil); tc != nil {
		t.Fatalf("nil cfg returned non-nil client: %#v", tc)
	}

	cases := []struct {
		name string
		cfg  *config.Config
	}{
		{"qbittorrent nil ptr", &config.Config{QBUrl: "http://qb:8080"}},
		{"transmission nil ptr", &config.Config{TransmissionURL: "http://tr:9091"}},
		{"rtorrent nil ptr", &config.Config{RTorrentURL: "http://rt:8080"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := SelectTorrentClient(tc.cfg, nil, nil, nil); got != nil {
				t.Fatalf("SelectTorrentClient returned typed-nil interface: %#v", got)
			}
		})
	}
}
