package protobufquery

import (
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
)

// buildExtensionFile creates the equivalent of the following proto2 file
//
//	syntax = "proto2";
//	package test;
//
//	message Base {
//	  optional string name = 1;
//	  extensions 100 to max;
//	}
//
//	message Vendor {
//	  extensions 1 to max;
//	}
//
//	message Port {
//	  optional string if_name = 1;
//	}
//
//	extend Base {
//	  repeated string labels = 102;
//	  optional Vendor vendor = 100;
//	  optional int32  count  = 101;
//	}
//
//	extend Vendor {
//	  repeated Port ports = 1;
//	}
func buildExtensionFile(t *testing.T) protoreflect.FileDescriptor {
	t.Helper()

	optional := descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum()
	repeated := descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum()
	tString := descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()
	tInt32 := descriptorpb.FieldDescriptorProto_TYPE_INT32.Enum()
	tMessage := descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum()

	fdp := &descriptorpb.FileDescriptorProto{
		Name:    proto.String("extension_test.proto"),
		Package: proto.String("test"),
		Syntax:  proto.String("proto2"),
		MessageType: []*descriptorpb.DescriptorProto{
			{
				Name: proto.String("Base"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{Name: proto.String("name"), Number: proto.Int32(1), Label: optional, Type: tString},
				},
				ExtensionRange: []*descriptorpb.DescriptorProto_ExtensionRange{
					{Start: proto.Int32(100), End: proto.Int32(536870912)},
				},
			},
			{
				Name: proto.String("Vendor"),
				ExtensionRange: []*descriptorpb.DescriptorProto_ExtensionRange{
					{Start: proto.Int32(1), End: proto.Int32(536870912)},
				},
			},
			{
				Name: proto.String("Port"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{Name: proto.String("if_name"), Number: proto.Int32(1), Label: optional, Type: tString},
				},
			},
		},
		Extension: []*descriptorpb.FieldDescriptorProto{
			// Intentionally declared out of field-number order
			{
				Name:     proto.String("labels"),
				Number:   proto.Int32(102),
				Label:    repeated,
				Type:     tString,
				Extendee: proto.String(".test.Base"),
			},
			{
				Name:     proto.String("vendor"),
				Number:   proto.Int32(100),
				Label:    optional,
				Type:     tMessage,
				TypeName: proto.String(".test.Vendor"),
				Extendee: proto.String(".test.Base"),
			},
			{
				Name:     proto.String("count"),
				Number:   proto.Int32(101),
				Label:    optional,
				Type:     tInt32,
				Extendee: proto.String(".test.Base"),
			},
			{
				Name:     proto.String("ports"),
				Number:   proto.Int32(1),
				Label:    repeated,
				Type:     tMessage,
				TypeName: proto.String(".test.Port"),
				Extendee: proto.String(".test.Vendor"),
			},
		},
	}

	fd, err := protodesc.NewFile(fdp, nil)
	require.NoError(t, err)
	return fd
}

func TestParseExtensions(t *testing.T) {
	fd := buildExtensionFile(t)
	msgs := fd.Messages()
	exts := fd.Extensions()

	xLabels := dynamicpb.NewExtensionType(exts.ByName("labels"))
	xVendor := dynamicpb.NewExtensionType(exts.ByName("vendor"))
	xCount := dynamicpb.NewExtensionType(exts.ByName("count"))
	xPorts := dynamicpb.NewExtensionType(exts.ByName("ports"))

	// Build the nested vendor message carrying the ports extension
	vendor := dynamicpb.NewMessage(msgs.ByName("Vendor"))
	ports := vendor.Mutable(xPorts.TypeDescriptor()).List()
	for _, name := range []string{"ge-0/0/0", "ge-0/0/1"} {
		port := dynamicpb.NewMessage(msgs.ByName("Port"))
		port.Set(port.Descriptor().Fields().ByName("if_name"), protoreflect.ValueOfString(name))
		ports.Append(protoreflect.ValueOfMessage(port))
	}

	// Build the base message with a regular field and several extensions
	base := dynamicpb.NewMessage(msgs.ByName("Base"))
	base.Set(base.Descriptor().Fields().ByName("name"), protoreflect.ValueOfString("router"))
	base.Set(xVendor.TypeDescriptor(), protoreflect.ValueOfMessage(vendor))
	base.Set(xCount.TypeDescriptor(), protoreflect.ValueOfInt32(42))
	labels := base.Mutable(xLabels.TypeDescriptor()).List()
	labels.Append(protoreflect.ValueOfString("core"))
	labels.Append(protoreflect.ValueOfString("edge"))

	// Make sure the extensions also survive a serialization round-trip
	buf, err := proto.Marshal(base)
	require.NoError(t, err)

	resolver := new(protoregistry.Types)
	for _, x := range []protoreflect.ExtensionType{xLabels, xVendor, xCount, xPorts} {
		require.NoError(t, resolver.RegisterExtension(x))
	}
	decoded := dynamicpb.NewMessage(msgs.ByName("Base"))
	require.NoError(t, proto.UnmarshalOptions{Resolver: resolver}.Unmarshal(buf, decoded))

	for name, msg := range map[string]protoreflect.Message{"constructed": base, "decoded": decoded} {
		t.Run(name, func(t *testing.T) {
			doc, err := Parse(msg)
			require.NoError(t, err)

			expected := `<?xml version="1.0"?>` +
				`<name>router</name>` +
				`<vendor><ports><if_name>ge-0/0/0</if_name></ports><ports><if_name>ge-0/0/1</if_name></ports></vendor>` +
				`<count>42</count>` +
				`<labels><element>core</element><element>edge</element></labels>`
			require.Equal(t, expected, doc.OutputXML())

			nodes, err := QueryAll(doc, "//vendor/ports/if_name")
			require.NoError(t, err)
			require.Len(t, nodes, 2)
			require.Equal(t, "ge-0/0/0", nodes[0].InnerText())
			require.Equal(t, "ge-0/0/1", nodes[1].InnerText())
		})
	}
}
