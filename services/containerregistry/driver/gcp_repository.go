package driver

// GCPFormatTag is the repository tag with the format of an Artifact Registry
// repository. CreateRepository on GCP refuses one that is no format. A repository
// made without the tag holds images, and Repository.Format reports DOCKER.
const GCPFormatTag = "cloudemu:gcpArFormat"

// GCPModeTag is the repository tag with the mode of an Artifact Registry
// repository. One made without the tag is a standard repository.
const GCPModeTag = "cloudemu:gcpArMode"
