// Generates docs/reference/endpoints.md from the server's OpenAPI document,
// so the API reference cannot drift from what the server serves.
// Run by `npm run build` and `npm run dev`; the output is not committed.
import { readFileSync, writeFileSync, mkdirSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'

const here = dirname(fileURLToPath(import.meta.url))
const specPath = join(here, '..', '..', 'internal', 'httpapi', 'openapi.json')
const outPath = join(here, '..', 'reference', 'endpoints.md')
const spec = JSON.parse(readFileSync(specPath, 'utf8'))

const METHODS = ['get', 'post', 'put', 'patch', 'delete']

// Text from the spec goes into Markdown that Vue compiles: escape what would
// be read as HTML, interpolation or a table cell break, outside inline code.
function text(s = '') {
  return String(s)
    .split(/(`[^`]*`)/)
    .map((part, i) => (i % 2 ? part : part.replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/\{\{/g, '&#123;&#123;')))
    .join('')
    .replace(/\|/g, '\\|')
    .replace(/\r?\n+/g, ' ')
}

function refName(ref) {
  return ref.split('/').pop()
}

function resolve(obj) {
  // Resolves a local $ref such as #/components/parameters/Limit.
  if (!obj || !obj.$ref) return obj
  const path = obj.$ref.replace(/^#\//, '').split('/')
  return path.reduce((o, k) => o[k], spec)
}

function anchor(name) {
  return 'schema-' + name.toLowerCase()
}

function typeOf(s) {
  if (!s) return ''
  if (s.$ref) return `[${refName(s.$ref)}](#${anchor(refName(s.$ref))})`
  if (s.oneOf) return s.oneOf.map(typeOf).join(' or ')
  if (s.anyOf) return s.anyOf.map(typeOf).join(' or ')
  if (s.allOf) return s.allOf.map(typeOf).join(' and ')
  if (s.enum) return s.enum.map((v) => '`' + JSON.stringify(v).replace(/^"|"$/g, '') + '`').join(', ')
  if (s.const !== undefined) return '`' + s.const + '`'
  const types = Array.isArray(s.type) ? s.type : [s.type || 'any']
  return types
    .map((t) => {
      if (t === 'array') return (s.items ? typeOf(s.items) : 'any') + ' list'
      if (t === 'object' && s.additionalProperties && typeof s.additionalProperties === 'object')
        return 'map of ' + typeOf(s.additionalProperties)
      if (t === 'string' && s.format) return `string (${s.format})`
      return t
    })
    .join(' or ')
}

function constraints(s) {
  if (!s) return ''
  const out = []
  if (s.default !== undefined) out.push('default `' + JSON.stringify(s.default) + '`')
  if (s.minimum !== undefined) out.push('min ' + s.minimum)
  if (s.maximum !== undefined) out.push('max ' + s.maximum)
  if (s.maxLength !== undefined) out.push('at most ' + s.maxLength + ' characters')
  if (s.pattern) out.push('pattern `' + s.pattern + '`')
  if (s.examples?.length) out.push('example `' + JSON.stringify(s.examples[0]).replace(/^"|"$/g, '') + '`')
  return out.join(', ')
}

function describe(s, description = s?.description) {
  const c = constraints(s)
  const d = text(description)
  return d && c ? `${d} (${c})` : d || c
}

function bodySchema(content) {
  const json = content?.['application/json']
  return json?.schema ? typeOf(json.schema) : ''
}

const lines = []
const w = (s = '') => lines.push(s)

w('---')
w('outline: [2, 3]')
w('---')
w()
w('<!-- Generated from internal/httpapi/openapi.json by docs/.vitepress/gen-api.mjs. Do not edit. -->')
w()
w('# Endpoints')
w()
w(text(spec.info.description))
w()
w(`Every path below is relative to \`${spec.servers?.[0]?.url ?? '/'}\`. The same document is served by every Clockwork server at \`GET /api/v1/openapi.json\` (OpenAPI ${spec.openapi}), for code generators and API clients.`)
w()

const tags = spec.tags ?? []
const byTag = new Map(tags.map((t) => [t.name, []]))
for (const [path, item] of Object.entries(spec.paths)) {
  for (const m of METHODS) {
    const op = item[m]
    if (!op) continue
    const tag = op.tags?.[0] ?? 'other'
    if (!byTag.has(tag)) byTag.set(tag, [])
    byTag.get(tag).push({ path, method: m, op, shared: item.parameters ?? [] })
  }
}

for (const [tag, ops] of byTag) {
  if (!ops.length) continue
  const info = tags.find((t) => t.name === tag)
  w(`## ${tag[0].toUpperCase() + tag.slice(1)}`)
  w()
  if (info?.description) {
    w(text(info.description))
    w()
  }
  for (const { path, method, op, shared } of ops) {
    w(`### ${op.summary ? text(op.summary) : method.toUpperCase() + ' ' + path}`)
    w()
    w('```http')
    w(`${method.toUpperCase()} ${spec.servers?.[0]?.url ?? ''}${path}`)
    w('```')
    w()
    if (op.description) {
      w(text(op.description))
      w()
    }
    if (op.security && op.security.length === 0) {
      w('No authentication needed.')
      w()
    }
    const params = [...shared, ...(op.parameters ?? [])].map(resolve)
    if (params.length) {
      w('| Parameter | In | Type | Description |')
      w('|---|---|---|---|')
      for (const p of params) {
        w(`| \`${p.name}\`${p.required ? ' (required)' : ''} | ${p.in} | ${typeOf(p.schema)} | ${describe(p.schema, p.description)} |`)
      }
      w()
    }
    if (op.requestBody) {
      const rb = resolve(op.requestBody)
      w(`**Request body:** ${bodySchema(rb.content)}${rb.required ? '' : ' (optional)'}`)
      w()
    }
    w('| Status | Meaning | Body |')
    w('|---|---|---|')
    for (const [code, r0] of Object.entries(op.responses ?? {})) {
      const r = resolve(r0)
      w(`| \`${code}\` | ${text(r.description)} | ${bodySchema(r.content)} |`)
    }
    w()
  }
}

w('## Schemas')
w()
for (const [name, s] of Object.entries(spec.components?.schemas ?? {})) {
  w(`### ${name} {#${anchor(name)}}`)
  w()
  if (s.description) {
    w(text(s.description))
    w()
  }
  const parts = s.allOf ? s.allOf : [s]
  const refs = parts.filter((p) => p.$ref)
  if (refs.length) {
    w('Everything in ' + refs.map(typeOf).join(' and ') + ', plus:')
    w()
  }
  const props = Object.assign({}, ...parts.filter((p) => p.properties).map((p) => p.properties))
  const required = new Set(parts.flatMap((p) => p.required ?? []))
  if (Object.keys(props).length) {
    w('| Field | Type | Description |')
    w('|---|---|---|')
    for (const [field, fs] of Object.entries(props)) {
      w(`| \`${field}\`${required.has(field) ? ' (required)' : ''} | ${typeOf(fs)} | ${describe(fs)} |`)
    }
    w()
  } else if (!refs.length) {
    w(`Type: ${typeOf(s)}${constraints(s) ? '. ' + constraints(s) : ''}`)
    w()
  }
}

mkdirSync(dirname(outPath), { recursive: true })
writeFileSync(outPath, lines.join('\n'))
console.log(`wrote ${outPath}`)
