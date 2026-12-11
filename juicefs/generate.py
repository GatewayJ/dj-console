"""Generate typed mount RPC adapters from the pinned meta.Meta interface."""
import re


OPERATIONS = """
StatFS Access Lookup Resolve GetAttr SetAttr CheckSetAttr Truncate Fallocate
ReadLink Symlink Mknod Mkdir Unlink BatchUnlink Rmdir Rename Link Readdir Create
Open Close Read NewSlice Write InvalidateChunkCache CopyFileRange GetXattr
ListXattr SetXattr RemoveXattr Flock Getlk Setlk Chroot
SetFacl GetFacl GetParents GetPaths
""".split()


class Argument:
    def __init__(self, name, typ):
        self.name = name
        self.typ = typ
        self.field = "Arg" + name.lstrip("_")[:1].upper() + name.lstrip("_")[1:]
        self.pointer = typ.startswith("*")

    def declaration(self):
        typ = f"rpcPointer[{self.typ[1:]}]" if self.pointer else self.typ.replace("...", "[]")
        return self.field + " " + typ

    def pack(self):
        return f"packPointer({self.name})" if self.pointer else self.name

    def unpack(self):
        suffix = ".pointer()" if self.pointer else "..." if self.typ.startswith("...") else ""
        return "req." + self.field + suffix


def parameters(signature):
    # The pinned methods have a single level of nested callback signatures.
    pending = []
    for part in re.split(r", (?![^()]*\))", signature):
        if " " not in part:
            pending.append(part)
            continue
        name, typ = part.split(" ", 1)
        for ident in pending + [name]:
            yield Argument(ident, typ)
        pending.clear()


def generate(tree):
    source = (tree / "pkg/meta/interface.go").read_text()
    definitions = []
    dispatch = []
    for op in OPERATIONS:
        match = re.search(r"^\s*" + op + r"\((.*)\) (.+)$", source, re.M)
        args, result = match.groups()
        fields = list(parameters(args))[1:]  # the caller context travels separately
        data = fields
        pointers = [a for a in data if a.pointer]
        inputs = "\n".join(a.declaration() for a in data)
        outputs = [a.declaration() for a in pointers]
        params = ", ".join(["ctx"] + [a.unpack() for a in fields])
        packed = ", ".join(a.pack() for a in data)
        native = f"native.{op}({params})"
        server = [f"reply.set({native})"]
        client = ["if err != nil { return callErrno(ctx, err) }"]
        for a in pointers:
            server.append(f"reply.{a.field} = req.{a.field}")
            client.append(f"reply.{a.field}.copyTo({a.name})")
        client.append("return reply.errno()")
        if op in ("GetParents", "GetPaths"):
            outputs.append("Value " + result)
            server = [f"reply.Value = {native}"]
            client = ["if err != nil { return nil }", "return reply.Value"]
        # Convert platform constants at both ends of the RPC boundary.
        convert = {
            "Open": ("flags", "translateOpen", "nativeOpen", "wireOpen"),
            "Create": ("flags", "translateOpen", "nativeOpen", "wireOpen"),
            "SetXattr": ("flags", "translateValue", "nativeXattr", "wireValues"),
            "Setlk": ("ltype", "translateValue", "nativeLock", "wireValues"),
            "Flock": ("ltype", "translateValue", "nativeLock", "wireValues"),
        }
        prepare = ""
        if op == "Chroot":
            prepare = """if m.resumed {
                var alreadyApplied bool
                m.initialChroot.Do(func() { alreadyApplied = subdir == m.conf.Subdir })
                if alreadyApplied { return 0 }
            }"""
        if op in convert:
            field, fn, local, wire = convert[op]
            wire_field = "req.Arg" + field.capitalize()
            prepare = f"{field} = {fn}({field}, {local}, {wire})"
            server.insert(0, f"{wire_field} = {fn}({wire_field}, {wire}, {local})")
        if op == "Getlk":
            prepare = "if ltype != nil { v := translateValue(*ltype, nativeLock, wireValues); original := ltype; ltype = &v; defer func(){ *original = translateValue(v, wireValues, nativeLock) }() }"
            server.insert(0, "req.ArgLtype.Value = translateValue(req.ArgLtype.Value, wireValues, nativeLock)")
            server.append("reply.ArgLtype.Value = translateValue(reply.ArgLtype.Value, nativeLock, wireValues)")

        definitions.extend([
            f"type request{op} struct {{\n{inputs}\n}}",
            f"type response{op} struct {{\nRPCStatus\n" + "\n".join(outputs) + "\n}",
            f"func (m *rpcMeta) {op}({args}) {result} {{\nvar reply response{op}\n{prepare}\n"
            f'err := m.call(ctx, "{op}", request{op}{{{packed}}}, &reply)\n' + "\n".join(client) + "\n}",
        ])
        dispatch.append(f'case "{op}":\nreturn serveTyped(w, r, func(req request{op}) response{op} {{\n'
                        f"var reply response{op}\n" + "\n".join(server) + "\nreturn reply\n})")
    header = '''// Code generated from JuiceFS v1.4.2 meta.Meta by generate.py. DO NOT EDIT.
package meta
import (
    "net/http"
    "syscall"
    "time"
    aclAPI "github.com/juicedata/juicefs/pkg/acl"
)
'''
    router = """func dispatchMount(native Meta, ctx Context, w http.ResponseWriter, r *http.Request, method string) bool {
if dispatchProgress(native, ctx, w, r, method) { return true }
switch method {
"""
    (tree / "pkg/meta/djfs_generated.go").write_text(
        header + "\n\n".join(definitions) + "\n\n" + router + "\n".join(dispatch) + "\n}\nreturn false\n}\n")
