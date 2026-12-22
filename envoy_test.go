package envoy

import (
	"fmt"
	"time"
	"testing"

	"github.com/unitoftime/envoy/net"

	"github.com/unitoftime/cod/backend"
)

//go:generate cod

// Define Services
type TestServiceApiStruct struct {
	DoThing RpcDef[ServerReq, ServerResp]
	HandleMsg MsgDef[ServerMsg]
}

type TestServiceClientApiStruct struct {
	ClientDoThing RpcDef[ClientReq, ClientResp]
}


//cod:struct
type ServerMsg struct {
	Val uint16
}
//cod:struct
type ServerReq struct {
	Val uint16
}
//cod:struct
type ServerResp struct {
	Val uint16
}

type TestService struct {
}
func (s *TestService) DoThing(r ServerReq) ServerResp {
	return ServerResp{
		r.Val + 1,
	}
}

//cod:struct
type ClientReq struct {
	Val uint16
}
//cod:struct
type ClientResp struct {
	Val uint16
}

type TestServiceClient struct {
}
func (s *TestServiceClient) ClientDoThing(r ClientReq) ClientResp {
	return ClientResp{
		r.Val + 100,
	}
}

func TestRpc(t *testing.T) {
	interfaceDef := NewInterfaceDef[TestServiceApiStruct, TestServiceClientApiStruct]()

	listenConfig := net.ListenConfig{
		Url: "tcp://localhost:0",
	}
	listener, err := listenConfig.Listen()
	if err != nil { t.Fatal(err) }
	defer listener.Close()

	// Server
	serverErr := make(chan error, 1)
	received := make(chan ServerMsg, 1)
	go func() {
		serverErr <- func() error {
			sock, err := listener.Accept()
			if err != nil { return err }

			ts := &TestService{}
			server := interfaceDef.NewServer(nil)
			server.Handler.DoThing.Register(ts.DoThing)
			server.Handler.HandleMsg.Register(func(msg ServerMsg) { received <- msg })
			server.Connect(sock)

			resp, err := server.Call.ClientDoThing.Call(ClientReq{1})
			if err != nil { return err }
			if resp.Val != 101 { return fmt.Errorf("wrong client response: %v", resp) }

			<-server.Done() // The server's side closes once the client is gone
			return nil
		}()
	}()

	// Client
	sock := net.NewDialSocket(net.TcpDialer{
		Url: "tcp://" + listener.Addr().String(),
	})

	ts := &TestServiceClient{}
	client := interfaceDef.NewClient(nil)
	client.Handler.ClientDoThing.Register(ts.ClientDoThing)
	client.Connect(sock)

	err = sock.Wait()
	if err != nil { t.Fatal(err) }

	resp, err := client.Call.DoThing.Call(ServerReq{5})
	if err != nil { t.Fatal(err) }
	if resp.Val != 6 { t.Fatalf("wrong server response: %v", resp) }

	// Note: What was sent before a close still has to arrive
	err = client.Call.HandleMsg.Send(ServerMsg{9})
	if err != nil { t.Fatal(err) }
	err = client.Close()
	if err != nil { t.Fatal(err) }

	select {
	case msg := <-received:
		if msg.Val != 9 { t.Fatalf("wrong message: %v", msg) }
	case <-time.After(5 * time.Second):
		t.Fatal("message never arrived")
	}
	select {
	case err := <-serverErr:
		if err != nil { t.Fatal(err) }
	case <-time.After(5 * time.Second):
		t.Fatal("server never closed")
	}
}


// --------------------------------------------------------------------------------
// - Cod generated for tests
// Note: weird setup, normally these would be in another file but because the structs are defined in the test file we have to copy them into here
// --------------------------------------------------------------------------------

func (t ServerMsg) EncodeCod(bs []byte) []byte {

	bs = backend.WriteVarUint16(bs, (t.Val))

	return bs
}

func (t *ServerMsg) DecodeCod(bs []byte) (int, error) {
	var err error
	var n int
	var nOff int

	{
		var decoded uint16
		decoded, nOff, err = backend.ReadVarUint16(bs[n:])
		if err != nil {
			return 0, err
		}
		n += nOff
		t.Val = (decoded)
	}

	return n, err
}

func (t ServerReq) EncodeCod(bs []byte) []byte {

	bs = backend.WriteVarUint16(bs, (t.Val))

	return bs
}

func (t *ServerReq) DecodeCod(bs []byte) (int, error) {
	var err error
	var n int
	var nOff int

	{
		var decoded uint16
		decoded, nOff, err = backend.ReadVarUint16(bs[n:])
		if err != nil {
			return 0, err
		}
		n += nOff
		t.Val = (decoded)
	}

	return n, err
}

func (t ServerResp) EncodeCod(bs []byte) []byte {

	bs = backend.WriteVarUint16(bs, (t.Val))

	return bs
}

func (t *ServerResp) DecodeCod(bs []byte) (int, error) {
	var err error
	var n int
	var nOff int

	{
		var decoded uint16
		decoded, nOff, err = backend.ReadVarUint16(bs[n:])
		if err != nil {
			return 0, err
		}
		n += nOff
		t.Val = (decoded)
	}

	return n, err
}

func (t ClientReq) EncodeCod(bs []byte) []byte {

	bs = backend.WriteVarUint16(bs, (t.Val))

	return bs
}

func (t *ClientReq) DecodeCod(bs []byte) (int, error) {
	var err error
	var n int
	var nOff int

	{
		var decoded uint16
		decoded, nOff, err = backend.ReadVarUint16(bs[n:])
		if err != nil {
			return 0, err
		}
		n += nOff
		t.Val = (decoded)
	}

	return n, err
}

func (t ClientResp) EncodeCod(bs []byte) []byte {

	bs = backend.WriteVarUint16(bs, (t.Val))

	return bs
}

func (t *ClientResp) DecodeCod(bs []byte) (int, error) {
	var err error
	var n int
	var nOff int

	{
		var decoded uint16
		decoded, nOff, err = backend.ReadVarUint16(bs[n:])
		if err != nil {
			return 0, err
		}
		n += nOff
		t.Val = (decoded)
	}

	return n, err
}
