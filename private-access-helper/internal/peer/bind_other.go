//go:build !darwin

package peer

import "golang.zx2c4.com/wireguard/conn"

func (p Profile) Bind() conn.Bind { return conn.NewDefaultBind() }
