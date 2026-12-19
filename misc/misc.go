package misc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"mime"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/tonymet/gcloud-go/github"
	"github.com/tonymet/gcloud-go/googleapis/auth"
	gpubsub "github.com/tonymet/gcloud-go/googleapis/pubsub"
	gstorage "github.com/tonymet/gcloud-go/googleapis/storage"
	"github.com/tonymet/gcloud-go/kms"
	_ "golang.org/x/crypto/x509roots/fallback"
)

var (
	ErrReleaseExists = fmt.Errorf("release already exists")
)

func init() {
	if err := mime.AddExtensionType(".sig", "application/octet-stream"); err != nil {
		log.Printf("Warning: failed to add mime type for .sig: %v", err)
	}
	if err := mime.AddExtensionType(".gz", "application/x-gtar-compressed"); err != nil {
		log.Printf("Warning: failed to add mime type for .gz: %v", err)
	}
	if err := mime.AddExtensionType(".tar.gz", "application/x-gtar-compressed"); err != nil {
		log.Printf("Warning: failed to add mime type for .tar.gz: %v", err)
	}
}

func logErr(format string, params ...any) {
	if len(params) > 0 {
		fmt.Fprintf(os.Stderr, format, params...)
	} else {
		fmt.Fprint(os.Stderr, format)
	}
}

type BuildCommand struct {
	Command string `json:"command"`
	Version string `json:"cloud_sdk_version"`
}

func (bc BuildCommand) toJson() ([]byte, error) {
	if b, err := json.Marshal(bc); err != nil {
		return []byte{}, err
	} else {
		return b, nil
	}
}

// uploadFile uploads an object.
func SetObject(bucket, object, contents string) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	httpClient, err := auth.NewHTTPClient(ctx, gstorage.ScopeReadWrite)
	if err != nil {
		panic(err)
	}
	client := gstorage.NewClient(httpClient)
	if err := client.UploadObject(ctx, bucket, object, "text/plain", strings.NewReader(contents)); err != nil {
		panic(err)
	}
	return nil
}

func SyncDown(bucket, prefix string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	httpClient, err := auth.NewHTTPClient(ctx, gstorage.ScopeReadOnly)
	if err != nil {
		panic(err)
	}
	client := gstorage.NewClient(httpClient)
	objects, err := client.ListObjects(ctx, bucket, prefix)
	if err != nil {
		log.Fatal(err)
	}
	for _, attrs := range objects {
		logErr("name: %s\n", attrs.Name)
		switch {
		case strings.HasSuffix(attrs.Name, "/"):
			if err := os.MkdirAll(attrs.Name, 0750); err != nil {
				panic(err)
			}
		default:
			h, err := client.DownloadObject(ctx, bucket, attrs.Name)
			if err != nil {
				panic(err)
			}
			f, err := os.Create(attrs.Name)
			if err != nil {
				h.Close()
				panic(err)
			}
			if _, err := io.Copy(f, h); err != nil {
				h.Close()
				f.Close()
				panic(err)
			}
			h.Close()
			f.Close()
		}
	}
}
func GetObjectStdout(bucket, object string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	r := GetObject(ctx, bucket, object)
	defer r.Close()
	if _, err := io.Copy(os.Stdout, r); err != nil {
		panic(err)
	}
}

func GetObjectContents(bucket, object string) string {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	r := GetObject(ctx, bucket, object)
	defer r.Close()
	var result strings.Builder
	if _, err := io.Copy(&result, r); err != nil {
		panic(err)
	}
	return result.String()
}

func GetObject(ctx context.Context, bucket, object string) io.ReadCloser {
	httpClient, err := auth.NewHTTPClient(ctx, gstorage.ScopeReadOnly)
	if err != nil {
		panic(err)
	}
	client := gstorage.NewClient(httpClient)
	r, err := client.DownloadObject(ctx, bucket, object)
	if err != nil {
		panic(err)
	}
	return r
}

func PubSubPush(project, topic string, object any) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	httpClient, err := auth.NewHTTPClient(ctx, gpubsub.Scope)
	if err != nil {
		panic(err)
	}
	c := gpubsub.NewClient(httpClient)
	marshalled, err := json.Marshal(object)
	if err != nil {
		return err
	}
	_, err = c.Publish(ctx, project, topic, marshalled)
	return err
}

func IncrementVersion(v string) string {
	major := strings.Split(v, ".")
	if val, err := strconv.ParseInt(major[0], 10, 32); err != nil {
		panic(err)
	} else {
		return fmt.Sprintf("%d.0.0", val+1)
	}
}

func GetActiveVersion(bucket, object string) string {
	return IncrementVersion(GetObjectContents(bucket, object))
}

func GithubRelease(args github.GithubArgs) error {
	owner, repo, file, commit := args.Owner, args.Repo, args.File, args.Commit
	var tagValue string
	if args.Tag != "" {
		tagValue = args.Tag
	} else {
		tagValue = time.Now().Format(time.DateOnly) + "-" + commit[0:7]
	}
	ctx := context.Background()
	r := github.CreateReleaseResponse{
		TagName:         tagValue,
		TargetCommitish: commit,
	}
	gc := github.AuthorizeClient(args.Token)
	if _, res, err := gc.GetReleaseByTag(owner, repo, tagValue); res != nil && res.StatusCode == 200 {
		return ErrReleaseExists
	} else if (res != nil && res.StatusCode != 404) || (err != nil && res == nil) {
		panic(err)
	}
	if repoObj, _, err := gc.GithubCreateRelease(owner, repo, r); err != nil {
		panic(err)
	} else if fileHandle, err := os.Open(file); err != nil { // #nosec G304
		panic(err)
	} else {
		fInfo, err := fileHandle.Stat()
		if err != nil {
			panic(err)
		}
		digest := sha256.New()
		tReader := io.TeeReader(fileHandle, digest)
		filename := path.Base(file)
		ext := path.Ext(filename)
		asset, _, err := gc.UploadReleaseAsset(owner, repo, repoObj.ID, filename, tReader, fInfo.Size(), mime.TypeByExtension(ext))
		if err != nil {
			panic(err)
		}
		if err := fileHandle.Close(); err != nil {
			return err
		}
		logErr("release ID: %+d\n", repoObj.ID)
		logErr("asset ID: %+x\n", asset.ID)
		if args.KeyPath != "" {
			var outWriter bytes.Buffer
			err = kms.SignAsymmetricDigest(ctx, &outWriter, args.KeyPath, digest)
			if err != nil {
				return err
			}
			assetSig, _, err := gc.UploadReleaseAsset(owner, repo, repoObj.ID, filename+".sig", &outWriter, int64(outWriter.Len()), mime.TypeByExtension(".sig"))
			if err != nil {
				return err
			}
			logErr("sig asset ID: %+x\n", assetSig.ID)
			// generate sig and write to file
		}
	}
	return nil
}

type KMSArgs struct {
	Filename, Output, Keypath string
}
