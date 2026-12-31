// One registry per compiled script. Context and drafts are supplied per event.
globalThis.__newapiUtil = (name, first = "", second = "") =>
  __hostUtility(JSON.stringify([name, String(first), String(second)]))

;(() => {
  const rules = new Map()
  let sealed = false
  const immutable = value => {
    if (value && typeof value === "object") {
      for (const child of Object.values(value)) immutable(child)
      Object.freeze(value)
    }
    return value
  }
  function register(kind) {
    const entries = []
    rules.set(kind, entries)
    const api = {
      on(match = {}) {
        function chain(conditions) {
          return {
            where(predicate) { return chain([...conditions, predicate]) },
            addHook(handler) {
              if (typeof handler !== "function") throw new TypeError("expected a Hook function")
              entries.push({match: Object.freeze({...match}), conditions, handler})
              return api
            },
          }
        }
        return chain([])
      },
    }
    return Object.freeze(api)
  }

  globalThis.request = register("request")
  globalThis.response = register("response")
  globalThis.upstream = Object.freeze({request: register("upstream_request"), error: register("upstream_error")})
  globalThis.stream = Object.freeze({...register("observe"), frame: register("frame")})
  globalThis.redaction = register("redact")

  for (const name of ["media","imageCompression","imageEviction","reasoning","toolPolicy",
    "toolResult","context","sampling","routing","retry","streamFrame","finish"]) {
    globalThis[name] = register(name)
  }

  function decide(name, input) {
    const entries = rules.get(name)
    if (!entries?.length) throw new TypeError("missing " + name + " rule")
    function select(item) {
      immutable(item)
      for (const rule of entries) {
        if (!Object.entries(rule.match).every(([key,value]) => item[key] === value)) continue
        if (!rule.conditions.every(test => test(item))) continue
        const value = rule.handler(item)
        if (!value || typeof value !== "object" || value.then) throw new TypeError("invalid lifecycle decision")
        return value
      }
      return {action:"default"}
    }
    if (name === "media" || name === "toolResult") return input.items.map(select)
    return select(input)
  }

  const tools = Object.freeze(Object.fromEntries(["search","fetch","safeguard","decide"].map(name =>
    [name, async args => {
      const text = __newapiUtil("tool", name, JSON.stringify(args))
      if (text === undefined) throw new Error("Tool unavailable")
      const result = JSON.parse(text)
      if (result.error) throw new Error(result.error)
      return result.value
    }]
  )))

  function draft(input) {
    const meta = {...input.route, model:input.info.model}
    switch (input.kind) {
      case "redact": return {items:input.items || [], matches:[]}
      case "observe": return {...meta, ...input.observe}
      case "upstream_error": return {...meta, ...input.upstream}
      case "frame": return {...meta, ...input.body}
      default: return {...meta, body:input.body, headers:input.headers, status:input.status_code, target:input.target}
    }
  }

  function readView() {
      let text = ""
      for (;;) {
        const part = __newapiUtil("view")
        if (part === undefined) throw new Error("Hook view unavailable or too large")
        if (!part) break
        text += part
      }
      return JSON.parse(text)
  }

  function requestDraft(input) {
    const fields = {...input.route, model:input.info.model}
    const initial = Object.keys(fields)
    let snapshot
    const load = () => {
      if (snapshot !== undefined) return
      const view = readView()
      snapshot = JSON.stringify({...fields,...view, model:input.info.model})
      Object.assign(fields, view, {model:fields.model})
    }
    const check = key => { if (!initial.includes(key)) load() }
    const it = new Proxy(fields, {
      get(obj,key) { check(key); return obj[key] },
      has(obj,key) { check(key); return key in obj },
      set(obj,key,value) {
        if (key !== "model" && initial.includes(key)) throw new TypeError("read-only route")
        check(key)
        obj[key] = value
        return true
      },
      ownKeys(obj) { load(); return Reflect.ownKeys(obj) },
      deleteProperty(obj,key) { if (initial.includes(key)) return false; load(); return delete obj[key] },
    })
    return {it, changes(result) {
      if (["reject","respond"].includes(result.action)) return result
      if (fields.model !== input.info.model) {
        if (typeof fields.model !== "string" || !fields.model.trim()) throw new TypeError("invalid model")
        result = {...result, action:"rewrite", model:fields.model}
      }
      if (snapshot !== undefined && JSON.stringify({...fields, model:input.info.model}) !== snapshot) {
        return {...result,action:"rewrite",body:fields}
      }
      return result
    }}
  }

  function eventDraft(input) {
    const it = draft(input)
    if (input.kind === "response" && it.family === "conversation") {
      let messages
      Object.defineProperty(it, "messages", {
        get() { return messages ??= immutable(readView() || []) }
      })
    }
    const before = JSON.stringify(it)
    return {it, changes(result) {
      if (input.kind === "redact") return {matches:result.matches || it.matches}
      if (["frame","observe","upstream_error"].includes(input.kind)) return result
      if (result.action && !["pass","rewrite"].includes(result.action)) return result
      if (JSON.stringify(it) === before) return result
      const original = JSON.parse(before)
      const delta = {}
      if (JSON.stringify(it.body) !== JSON.stringify(original.body)) delta.body = it.body
      for (const [name,value] of Object.entries(it.headers || {})) {
        if (JSON.stringify(value) !== JSON.stringify(original.headers?.[name])) {
          delta.headers = {...delta.headers,[name]:value}
        }
      }
      for (const key of ["path","query"]) {
        if (it.target?.[key] !== undefined && it.target[key] !== original.target?.[key]) {
          delta.target = {...delta.target,[key]:it.target[key]}
        }
      }
      return Object.keys(delta).length ? {...result,action:"rewrite",...delta} : result
    }}
  }

  globalThis.__dispatch = async (input, entry) => {
    if (!input.lifecycle && !input.route && entry) return entry(input)
    if (!sealed) {
      for (const group of rules.values()) Object.freeze(group)
      sealed = true
    }
    if (input.lifecycle) return decide(input.lifecycle,input.input)
    const entries = rules.get(input.kind) || []
    if (!entries.length && input.kind === "redact") throw new Error("missing redaction rule")
    const state = input.state || {}
    const ctx = Object.freeze({
      state, request:immutable({...input.info,...input.route}),
      session:immutable(input.session), config:immutable(input.config || globalThis.__hookConfig),
      tools:input.kind === "request" ? tools : undefined,
    })
    const {it,changes} = input.kind === "request" ? requestDraft(input) : eventDraft(input)
    let result = {}
    for (const rule of entries) {
      if (!Object.entries(rule.match).every(([key,value]) => it[key] === value)) continue
      let applies = true
      for (const predicate of rule.conditions) {
        if (!(await predicate(it,ctx))) { applies = false; break }
      }
      if (!applies) continue
      const value = await rule.handler(it,ctx)
      if (value && typeof value === "object") Object.assign(result,value)
      if (["reject","respond","fail","retry"].includes(result.action)) break
    }
    return {state, result:changes(result), frames:rules.get("frame").length > 0}
  }
})()
