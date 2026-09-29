# Native agent SNMP scan integration

Copy `snmp_scan.go` and `snmp_scan_test.go` into `rmmagent/agent/`.
Add pinned `github.com/gosnmp/gosnmp v1.45.0` to the agent module with `go get`.
The existing library handles BER/SNMP; no Python is invoked.

In `agent/rpc.go`, after successful decoding, add `if payload == nil { return }`
before dereferencing it. Inside `switch payload.Func`, add:

```go
case "snmp_capabilities":
    var encoded []byte
    if codec.NewEncoderBytes(&encoded, new(codec.MsgpackHandle)).Encode(map[string]any{"snmp_scan": true}) == nil {
        msg.Respond(encoded)
    }
case "snmp_scan":
    go func(p *NatsMsg) {
        response := nativeSNMPScan(p.Data)
        var encoded []byte
        if codec.NewEncoderBytes(&encoded, new(codec.MsgpackHandle)).Encode(response) == nil {
            msg.Respond(encoded)
        }
    }(payload)
```

Run `go test ./agent -run TestNativeSNMPScanBoundedFakeTransport` and crossbuild.
Tests inject a fake transport: they never send SNMP packets. Do not log `p.Data`.
The command permits one scan at a time, max 1024 IPv4 addresses, 64 workers,
1-second/no-retry UDP requests, and a 25-second total deadline. The backend
waits 28 seconds (within its default 30-second request deadline).

Register backend `registerSNMPScan(app)` separately. Agent artifacts must be rebuilt
before the native route can work; older agents fail the bounded 1-second capability check with an explicit upgrade/connection message. This is
identity discovery only, not OID inventory, counters, or scheduled polling.
