// TEMPORARY, for PR #114 only. Runs a throwaway Postgres and Redis until stopped.
package main

import (
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"

	"github.com/alicebob/miniredis/v2"
	pg "github.com/fergusstrange/embedded-postgres"
)

func main() {
	dir := os.Args[1]
	port, err := strconv.Atoi(os.Args[2])
	check(err)
	db := pg.NewDatabase(pg.DefaultConfig().Version(pg.V16).Port(uint32(port)).
		RuntimePath(filepath.Join(dir, "run")).DataPath(filepath.Join(dir, "data")).
		BinariesPath(filepath.Join(dir, "bin")).CachePath(filepath.Join(dir, "cache")))
	check(db.Start())
	defer db.Stop()
	r := miniredis.NewMiniRedis()
	check(r.StartAddr("127.0.0.1:" + strconv.Itoa(port+1)))
	fmt.Println("databases ready")
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)
	<-stop
}

func check(err error) {
	if err != nil {
		panic(err)
	}
}
