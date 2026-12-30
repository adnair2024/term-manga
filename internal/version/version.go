// Package version holds the program's version, shown by -version and sent in
// the User-Agent header so MangaDex can tell which client made a request.
package version

// Version is bumped when behavior or output changes.
const Version = "0.3.0"

// UserAgent is sent with MangaDex API and image requests.
const UserAgent = "mangapipeline/" + Version
