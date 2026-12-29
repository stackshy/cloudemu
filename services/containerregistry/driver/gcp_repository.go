package driver

// GCPFormatTag is the repository tag with the format of an Artifact Registry
// repository. CreateRepository on GCP refuses one that is no format. A repository
// made without the tag holds images.
const GCPFormatTag = "cloudemu:gcpArFormat"
