package main

import (
	"encoding/json"
	"fmt"
	"golang.org/x/crypto/ssh"
	"os"
	"time"
)

func main() {
	var c struct{ User, Key, HostKey string }
	if err := json.NewDecoder(os.Stdin).Decode(&c); err != nil {
		panic(err)
	}
	k, e := ssh.ParsePrivateKey([]byte(c.Key))
	if e != nil {
		panic(e)
	}
	pub, _, _, _, e := ssh.ParseAuthorizedKey([]byte(c.HostKey))
	if e != nil {
		panic(e)
	}
	client, e := ssh.Dial("tcp", "127.0.0.1:24001", &ssh.ClientConfig{User: c.User, Auth: []ssh.AuthMethod{ssh.PublicKeys(k)}, HostKeyCallback: ssh.FixedHostKey(pub), Timeout: 8 * time.Second})
	if e != nil {
		panic(e)
	}
	defer client.Close()
	session, e := client.NewSession()
	if e != nil {
		panic(e)
	}
	defer session.Close()
	out, e := session.Output("printf android-ssh-ok")
	if e != nil {
		panic(e)
	}
	fmt.Print(string(out))
}
