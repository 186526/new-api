# Extract descriptors pinned to agy 1.5.19 (default: $HOME/.local/bin/agy).
# From the repository root, with Python protobuf installed:
# python3 -B relay/channel/antigravity/descriptor_tools/project.py relay/channel/antigravity/request_descriptor.pb
# Set AGY_BINARY to override the binary path. Newer agy versions may legitimately produce different bytes.
import mmap, os, re, sys
from pathlib import Path
from google.protobuf.internal.decoder import _DecodeVarint
from google.protobuf.descriptor_pb2 import FileDescriptorProto

with open(os.environ.get('AGY_BINARY', Path.home() / '.local/bin/agy'), 'rb') as binary:
    data=mmap.mmap(binary.fileno(),0,access=mmap.ACCESS_READ)

def read_descriptor(start):
    result=FileDescriptorProto()
    cursor=start
    while cursor >= 0:
        field_start=cursor
        try:
            tag,cursor=_DecodeVarint(data,cursor)
            if tag>>3 not in {1,2,3,4,5,6,7,8,9,10,11,12,14} or tag == 10 and field_start != start:
                break
            if tag&7==2:
                size,cursor=_DecodeVarint(data,cursor)
                if size>len(data)-cursor: break
                cursor+=size
            elif tag&7==0:
                _,cursor=_DecodeVarint(data,cursor)
            else:
                break
            result.MergeFromString(data[field_start:cursor])
        except Exception:
            break
    return result

files={}
for path in re.finditer(rb'\x0a[\x10-\x7f][A-Za-z0-9_./-]+\.proto\x12',data):
    length=path.group()[1]
    if length!=len(path.group())-3: continue
    result=read_descriptor(path.start())
    if result.name and result.package and (result.message_type or result.enum_type or result.extension):
        if result.name not in files or len(result.SerializeToString()) > len(files[result.name].SerializeToString()):
            files[result.name]=result

if __name__=='__main__':
    for f in files.values():
        for m in f.message_type:
            fields={x.name for x in m.field}
            if sys.argv[1:] and m.name not in sys.argv[1:]: continue
            if {'project','request','model','request_id'}<=fields or 'enabled_credit_types' in fields or {'thinking_level','thinking_budget'}<=fields or (m.name in {'GenerationConfig','Content','Part','FunctionDeclaration','Schema',*sys.argv[1:]} and 'aiplatform.master' in f.package):
                print(f.name, f.syntax, m.name, [(x.name, x.number, x.type, x.type_name, x.proto3_optional, x.json_name) for x in m.field])
                for e in m.enum_type:
                    if any('LOW' == x.name or 'PREFIX' in x.name or 'CREDIT' in x.name for x in e.value):
                        print(e.name, [(x.name,x.number) for x in e.value])
