package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/tonymet/gcloud-go/rest"

	_ "golang.org/x/crypto/x509roots/fallback"
)

const (
	STATUS_FINALIZED = "FINALIZED"
	STATUS_CREATED   = "CREATED"
	OP_DEPLOY        = "deploy"
)

func newDeployFlags() (*flag.FlagSet, *string, *string, *string, *string) {
	fs := flag.NewFlagSet("deploy", flag.ExitOnError)
	flagTemp := fs.String("temp", os.TempDir(), "temp directory for staging files prior to upload")
	rest.FlagConn = fs.Int("connections", 8, "number of connections")
	flagSource := fs.String("source", "content", "Source directory for content")
	flagSite := fs.String("site", "default", "Name of site (not project)")
	flagFbTarget := fs.String("fbtarget", "prod", "Name of target in firebase.json")
	return fs, flagTemp, flagSource, flagSite, flagFbTarget
}

func newStorageFlags() (*flag.FlagSet, *string, *string, *string, *rest.StorageFilter) {
	fs := flag.NewFlagSet("storage", flag.ExitOnError)
	flagBucket := fs.String("bucket", "", "GCS Bucket")
	flagPrefix := fs.String("prefix", "/", "GCS Object Prefix")
	flagTarget := fs.String("target", ".", "Target Directory for download")
	var flagFilter rest.StorageFilter = rest.StorageFilterImages
	fs.Func("filter", "[default=filter] images|all how to filter files.", func(flag string) error {
		f, ok := rest.FilterMap[flag]
		if !ok {
			return errors.New(flag + " not found")
		}
		flagFilter = f
		return nil
	})
	return fs, flagBucket, flagPrefix, flagTarget, &flagFilter
}

func usage() {
	cmdDeploy, _, _, _, _ := newDeployFlags()
	cmdStorage, _, _, _, _ := newStorageFlags()
	fmt.Fprintf(os.Stderr, "usage: %s deploy|storage|storage-upload [options]\n options:\n", os.Args[0])
	cmdDeploy.PrintDefaults()
	fmt.Fprintf(os.Stderr, "storage:\n")
	cmdStorage.PrintDefaults()
}

func run(ctx context.Context, args []string) {
	if len(args) < 1 {
		usage()
		return
	}
	switch args[0] {
	case "deploy":
		cmdDeploy, flagTemp, flagSource, flagSite, flagFbTarget := newDeployFlags()
		if err := cmdDeploy.Parse(args[1:]); err != nil {
			panic(err)
		} else if client, err := rest.AuthorizeClientDefault(ctx); err != nil {
			panic(err)
		} else if cwd, err := os.Getwd(); err != nil {
			panic(err)
		} else if stagingDir, err := os.MkdirTemp(*flagTemp, "firebase-"); err != nil {
			panic(err)
		} else if config := rest.FirebaseConfigOrDefault(*flagFbTarget); false {
		} else if err := os.Chdir(*flagSource); err != nil {
			panic(err)
		} else if statusVersionCreate, err := client.RestCreateVersion(*flagSite, config); err != nil {
			panic(err)
		} else if statusVersionCreate.Status != STATUS_CREATED {
			panic("status not created")
		} else if popFiles, err := client.RestCreateVersionPopulateFiles(ctx, stagingDir, statusVersionCreate.Name); err != nil {
			panic(err)
		} else if err := client.RestUploadFileList(ctx, statusVersionCreate.Name, popFiles, stagingDir); err != nil {
			panic(err)
		} else if _, err := client.RestVersionSetStatus(statusVersionCreate.Name, STATUS_FINALIZED); err != nil {
			panic(err)
		} else if _, err := client.RestReleasesCreate(*flagSite, statusVersionCreate.Name); err != nil {
			panic(err)
		} else if err := os.Chdir(cwd); err != nil {
			panic(err)
		}
	case "storage":
		cmdStorage, flagBucket, flagPrefix, flagTarget, flagFilter := newStorageFlags()
		if err := cmdStorage.Parse(args[1:]); err != nil {
			panic(err)
		}
		if client, err := rest.AuthorizeClientDefault(ctx); err != nil {
			panic(err)
		} else if sClient, err := rest.NewAuthorizedStorageClient(ctx, client); err != nil {
			panic(err)
		} else if err := sClient.StorageDownload(ctx, *flagBucket, *flagPrefix, *flagTarget, *flagFilter); err != nil {
			panic(err)
		}
	case "storage-upload":
		cmdStorage, flagBucket, flagPrefix, flagTarget, _ := newStorageFlags()
		if err := cmdStorage.Parse(args[1:]); err != nil {
			panic(err)
		}
		if client, err := rest.AuthorizeClientDefault(ctx); err != nil {
			panic(err)
		} else if sClient, err := rest.NewAuthorizedStorageClient(ctx, client); err != nil {
			panic(err)
		} else if err := sClient.StorageUploadDirectory(ctx, *flagBucket, *flagPrefix, *flagTarget); err != nil {
			panic(err)
		}
	default:
		usage()
	}
}

func main() {
	run(context.Background(), os.Args[1:])
}
