globalThis.TextEncoder = class {
  encode(value = "") {
    const bytes = []
    for (const char of String(value)) {
      let code = char.codePointAt(0)
      if (code >= 0xd800 && code <= 0xdfff) code = 0xfffd
      if (code < 128) bytes.push(code)
      else if (code < 2048) bytes.push(192 | code >> 6, 128 | code & 63)
      else if (code < 65536) bytes.push(224 | code >> 12, 128 | code >> 6 & 63, 128 | code & 63)
      else bytes.push(240 | code >> 18, 128 | code >> 12 & 63, 128 | code >> 6 & 63, 128 | code & 63)
    }
    return new Uint8Array(bytes)
  }
}

;(() => {
  const host = globalThis.__hostUtility
  delete globalThis.__hostUtility
  const pack = arg => {
    if (arg instanceof ArrayBuffer) arg = new Uint8Array(arg)
    if (!ArrayBuffer.isView(arg)) return arg
    return {__pluginBytes: Array.from(new Uint8Array(arg.buffer, arg.byteOffset, arg.byteLength))}
  }
  const unpack = value => Array.isArray(value?.__pluginBytes)
    ? Uint8Array.from(value.__pluginBytes).buffer : value
  const bridge = name => (...args) => {
    let result = ""
    let chunk = host(JSON.stringify([name, args.map(pack)]))
    while (chunk) {
      result += chunk
      chunk = host("")
    }
    if (chunk === undefined) throw new Error("unavailable plugin utility: " + name)
    const answer = JSON.parse(result)
    if (answer.error) throw new Error(answer.error.replace(/^Error: /, ""))
    if (name === "fetch" && answer.value?.body) answer.value.body = unpack(answer.value.body)
    return unpack(answer.value)
  }
  const utils = {json: {clone:bridge("json.clone")}, responses: {
    input:bridge("responses.input"), videoText:bridge("responses.videoText")
  }}
  for (const name of ["fetch","paramOverride","attachments","media","mediaText","keywords",
    "hasCapability","unixNow","jwtSignHS256","sha256","hmacSHA256","signRS256","base64",
    "base64URL","base64URLDecode","uuid","volcSignV4"]) utils[name] = bridge(name)
  globalThis.utils = utils
  globalThis.console = {log:bridge("log")}
})()

function __invoke({op, path, args}) {
  if (args && !Array.isArray(args)) {
    for (const number of args.numbers) {
      const path = number.path
      let object = args.values
      for (const key of path.slice(0,-1)) object = object[key]
      object[path[path.length - 1]] = Number(number.value)
    }
    args = args.values
  }
  let parent, value = __module
  for (const key of path || []) {
    parent = value
    value = parent != null && Object.prototype.hasOwnProperty.call(parent,key) ? parent[key] : undefined
  }
  if (op === "inspect") {
    const callable = []
    const visited = new Set()
    function visit(object, keys) {
      if (typeof object === "function") { callable.push(keys); return }
      if (!object || typeof object !== "object" || visited.has(object) || keys.length > 12) return
      visited.add(object)
      for (const key of Object.keys(object)) visit(object[key], [...keys,key])
      visited.delete(object)
    }
    visit(value, [])
    const {meta,configSchema,samples,protocols,native} = value
    return JSON.stringify({
      exports:Object.keys(value).filter(key => value[key] !== undefined),
      callable, meta, configSchema, samples, protocols, native
    }, (_,member) => typeof member === "function" ? null : member)
  }
  switch (op) {
    case "exports": value = Object.keys(value).filter(key => value[key] !== undefined); break
    case "callable": value = typeof value === "function"; break
    case "export": break
    case "discard":
    case "call":
      if (typeof value !== "function") throw new TypeError("missing export " + path.join("."))
      value = value.apply(parent, args || [])
      if (value && typeof value.then === "function") throw new TypeError("async plugin result")
      if (op === "discard") return "null"
      break
    default: throw new Error("unknown plugin operation")
  }
  return JSON.stringify(value ?? null, (_, item) => {
    if (typeof item === "number" && !Number.isFinite(item)) throw new TypeError("json: unsupported value: " + (Number.isNaN(item) ? "NaN" : item > 0 ? "+Inf" : "-Inf"))
    return item
  })
}
