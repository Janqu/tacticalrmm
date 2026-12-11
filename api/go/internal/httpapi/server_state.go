package httpapi

import "sync"

// A Server is copied wherever only the database handle changes (report_archive.go,
// snmp_provision.go, snmp_writes.go, task_orphan_win.go, task_sync_win.go). State
// guarded by a mutex therefore lives behind this pointer: with the mutex and maps
// inside Server itself, every copy silently started its own ticket table, and
// `go vet` rejected the copies outright.
type serverState struct {
	remoteMu     sync.Mutex
	remote       map[string]remoteSessionTicket
	live         map[string]*remoteLive // guarded by remoteMu
	mcpRemote    *mcpRemoteManager      // guarded by remoteMu
	downloadsMu  sync.Mutex
	downloads    map[string]fileDownloadTicket
	proxyMu      sync.Mutex
	proxyUser    map[int64]int
	proxyAgent   map[string]int
	proxyTotal   int
	uploadScanMu sync.Mutex
	uploadScans  map[string]*uploadScan
}

func newServerState() *serverState {
	return &serverState{
		remote:      map[string]remoteSessionTicket{},
		downloads:   map[string]fileDownloadTicket{},
		proxyUser:   map[int64]int{},
		proxyAgent:  map[string]int{},
		uploadScans: map[string]*uploadScan{},
	}
}

// serverStateInit covers a Server built without New, which only tests do.
// ponytail: one package mutex per access; a mutex per Server is exactly what
// made the copies unsafe, and these paths run per session, not per request.
var serverStateInit sync.Mutex

func (s *Server) state() *serverState {
	serverStateInit.Lock()
	defer serverStateInit.Unlock()
	if s.tickets == nil {
		s.tickets = newServerState()
	}
	return s.tickets
}
