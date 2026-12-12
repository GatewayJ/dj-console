package main

import (
	"os"

	"github.com/juicedata/juicefs/cmd"
	"github.com/juicedata/juicefs/pkg/utils"
)

func main() {
	var err error
	if len(os.Args) > 1 && os.Args[1] == "djfs-meta-server" {
		err = runMetadataServer(os.Args[2:])
	} else {
		err = cmd.Main(os.Args)
	}
	if err != nil {
		utils.GetLogger("djfs").Fatal(err)
	}
}
