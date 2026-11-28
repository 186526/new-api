# Project descriptors from agy 1.5.19 (default: $HOME/.local/bin/agy).
# From the repository root, with Python protobuf installed:
# python3 -B relay/channel/antigravity/descriptor_tools/project.py relay/channel/antigravity/request_descriptor.pb
# Set AGY_BINARY to override the binary path. Newer agy versions may legitimately produce different bytes.
from collections import defaultdict
from google.protobuf.descriptor_pb2 import FileDescriptorSet, FileDescriptorProto
from extract import files
import sys

outer='.google.internal.cloud.code.v1internal.GenerateContentRequest'
inner='.google.cloud.aiplatform.master.GenerateContentRequest'
master='.google.cloud.aiplatform.master.'
roots={
    outer: 'project request_id request model user_agent request_type enabled_credit_types',
    inner: 'contents system_instruction cached_content tools tool_config labels safety_settings generation_config session_id continuation_token',
    master+'Part': 'text inline_data file_data function_call function_response executable_code code_execution_result thought thought_signature media_resolution media_processing video_metadata',
    master+'GenerationConfig': 'temperature top_p top_k candidate_count max_output_tokens stop_sequences response_logprobs logprobs presence_penalty frequency_penalty seed response_mime_type response_schema response_json_schema response_modalities media_resolution speech_config thinking_config image_config',
}
roots={name:set(fields.split()) for name,fields in roots.items()}
nodes={}
def collect(path, parent, msg):
    full=parent+'.'+msg.name
    nodes[full]=(path,msg,'message',parent)
    for child in msg.nested_type: collect(path,full,child)
    for child in msg.enum_type: nodes[full+'.'+child.name]=(path,child,'enum',full)
for path,file in files.items():
    for msg in file.message_type: collect(path,'.'+file.package,msg)
    for enum in file.enum_type: nodes['.'+file.package+'.'+enum.name]=(path,enum,'enum','.'+file.package)

selected=set()
edges=defaultdict(set)

def select(full):
    if full in selected: return
    path,node,kind,parent=nodes[full]
    selected.add(full)
    for field in kept_fields(full,node) if kind=='message' else []:
        target=field.type_name
        if not target: continue
        if target in nodes: select(target)
        target_path=nodes[target][0] if target in nodes else well_known[target]
        if path!=target_path: edges[path].add(target_path)
    while parent in nodes:
        selected.add(parent)
        parent=nodes[parent][3]

def kept_fields(full,node):
    return [field for field in node.field if full not in roots or field.name in roots[full]]

from google.protobuf import any_pb2, duration_pb2, empty_pb2, struct_pb2, timestamp_pb2, wrappers_pb2
wkt=[any_pb2, duration_pb2, empty_pb2, struct_pb2, timestamp_pb2, wrappers_pb2]
well_known={'.'+name:type.DESCRIPTOR.name for type in wkt for name in [d.full_name for d in type.DESCRIPTOR.message_types_by_name.values()]+[d.full_name for d in type.DESCRIPTOR.enum_types_by_name.values()]}
select(outer)

by_file=defaultdict(set)
for full in selected: by_file[nodes[full][0]].add(full)

def clean_enum(dst,src):
    dst.name=src.name
    if src.options.allow_alias: dst.options.allow_alias=True
    for value in src.value:
        next=dst.value.add(name=value.name,number=value.number)

def clean_message(full,dst,src):
    dst.name=src.name
    if src.options.map_entry: dst.options.map_entry=True
    indexes={}
    for field in kept_fields(full,src):
        if field.HasField('oneof_index'): indexes[field.oneof_index]=None
    for old_index in sorted(indexes):
        indexes[old_index]=len(dst.oneof_decl)
        dst.oneof_decl.add(name=src.oneof_decl[old_index].name)
    for field in kept_fields(full,src):
        keep=dst.field.add()
        keep.CopyFrom(field)
        keep.DiscardUnknownFields()
        keep.ClearField('options')
        if field.HasField('oneof_index'): keep.oneof_index=indexes[field.oneof_index]
    for nested in src.nested_type:
        name=full+'.'+nested.name
        if name in selected: clean_message(name,dst.nested_type.add(),nested)
    for enum in src.enum_type:
        if full+'.'+enum.name in selected: clean_enum(dst.enum_type.add(),enum)

result=FileDescriptorSet()
for type in wkt:
    if type.DESCRIPTOR.name not in by_file and any(type.DESCRIPTOR.name in dependencies for dependencies in edges.values()):
        d=FileDescriptorProto.FromString(type.DESCRIPTOR.serialized_pb)
        result.file.add().CopyFrom(d)
for path in sorted(by_file):
    src=files[path]
    dst=result.file.add(name=src.name,package=src.package,syntax=src.syntax or 'proto2')
    dst.dependency.extend(sorted(edges[path]))
    for node in src.message_type:
        full='.'+src.package+'.'+node.name
        if full in selected: clean_message(full,dst.message_type.add(),node)
    for node in src.enum_type:
        if '.'+src.package+'.'+node.name in selected: clean_enum(dst.enum_type.add(),node)
    print(f'{len(by_file[path]):3} {len(dst.SerializeToString()):5} {path}')
print(len(selected),len(result.SerializeToString()))
if len(sys.argv)>1:
    from pathlib import Path
    Path(sys.argv[1]).write_bytes(result.SerializeToString(deterministic=True))
