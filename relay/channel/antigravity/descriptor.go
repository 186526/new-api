package antigravity

import (
	_ "embed"
	"fmt"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
)

// The request-only descriptor set preserves field declaration order, types,
// numbers and presence from agy 1.5.19. The set is filtered to supported
// request fields and their transitive types. Regenerate with
// descriptor_tools/project.py when mapping additional wire fields.
//
//go:embed request_descriptor.pb
var requestDescriptorData []byte

var envelopeDescriptor, requestDescriptorErr = loadEnvelopeDescriptor()

func loadEnvelopeDescriptor() (protoreflect.MessageDescriptor, error) {
	var set descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(requestDescriptorData, &set); err != nil {
		return nil, fmt.Errorf("antigravity: decode request descriptors: %w", err)
	}
	files, err := protodesc.NewFiles(&set)
	if err != nil {
		return nil, fmt.Errorf("antigravity: load request descriptors: %w", err)
	}
	descriptor, err := files.FindDescriptorByName("google.internal.cloud.code.v1internal.GenerateContentRequest")
	if err != nil {
		return nil, err
	}
	return descriptor.(protoreflect.MessageDescriptor), nil
}
