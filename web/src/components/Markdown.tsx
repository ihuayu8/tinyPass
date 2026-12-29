import React, { useState } from 'react'
import ReactMarkdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import { Check, Copy } from 'lucide-react'

function extractText(node: React.ReactNode): string {
  if (typeof node === 'string' || typeof node === 'number') return String(node)
  if (Array.isArray(node)) return node.map(extractText).join('')
  if (React.isValidElement(node)) {
    return extractText((node.props as { children?: React.ReactNode }).children)
  }
  return ''
}

function CodeBlock({ code, lang }: { code: string; lang?: string }) {
  const [copied, setCopied] = useState(false)
  const copy = () => {
    navigator.clipboard.writeText(code)
    setCopied(true)
    setTimeout(() => setCopied(false), 1500)
  }
  return (
    <div className="my-1.5 overflow-hidden rounded-lg border border-border bg-black/70">
      <div className="flex items-center justify-between border-b border-border/60 px-2.5 py-1 font-mono text-[10px] text-muted-foreground">
        <span>{lang || 'code'}</span>
        <button
          type="button"
          onClick={copy}
          className="flex cursor-pointer items-center gap-1 transition-colors hover:text-foreground"
        >
          {copied ? <Check className="h-3 w-3 text-emerald-400" /> : <Copy className="h-3 w-3" />}
          {copied ? 'Copied' : 'Copy'}
        </button>
      </div>
      <pre className="overflow-x-auto p-2.5 font-mono text-[11px] leading-relaxed text-zinc-200">{code}</pre>
    </div>
  )
}

/** Full GitHub-flavored Markdown renderer for AI assistant messages. */
export const Markdown = React.memo(function Markdown({ content }: { content: string }) {
  return (
    <div className="markdown-body break-words text-xs leading-relaxed">
      <ReactMarkdown
        remarkPlugins={[remarkGfm]}
        components={{
          pre({ children }) {
            const child = React.Children.toArray(children)[0]
            if (React.isValidElement(child)) {
              const props = child.props as { className?: string; children?: React.ReactNode }
              const cls = props.className || ''
              const lang = /language-([\w-]+)/.exec(cls)?.[1]
              const code = extractText(props.children)
              return <CodeBlock code={code.replace(/\n$/, '')} lang={lang} />
            }
            return <pre className="overflow-x-auto">{children}</pre>
          },
          code({ children }) {
            return (
              <code className="rounded bg-secondary/80 px-1 py-0.5 font-mono text-[11px] text-blue-300">
                {children}
              </code>
            )
          },
          p({ children }) {
            return <p className="my-1.5 first:mt-0 last:mb-0">{children}</p>
          },
          h1({ children }) {
            return <h1 className="mb-1.5 mt-3 text-sm font-semibold text-foreground first:mt-0">{children}</h1>
          },
          h2({ children }) {
            return <h2 className="mb-1.5 mt-3 text-[13px] font-semibold text-foreground first:mt-0">{children}</h2>
          },
          h3({ children }) {
            return <h3 className="mb-1 mt-2.5 text-xs font-semibold text-foreground first:mt-0">{children}</h3>
          },
          h4({ children }) {
            return <h4 className="mb-1 mt-2 text-xs font-semibold text-foreground first:mt-0">{children}</h4>
          },
          h5({ children }) {
            return <h5 className="mb-1 mt-2 text-xs font-semibold text-foreground first:mt-0">{children}</h5>
          },
          h6({ children }) {
            return <h6 className="mb-1 mt-2 text-xs font-semibold text-muted-foreground first:mt-0">{children}</h6>
          },
          ul({ children }) {
            return <ul className="my-1.5 list-disc space-y-1 pl-5 marker:text-muted-foreground">{children}</ul>
          },
          ol({ children }) {
            return <ol className="my-1.5 list-decimal space-y-1 pl-5 marker:text-muted-foreground">{children}</ol>
          },
          li({ children }) {
            return <li className="pl-0.5">{children}</li>
          },
          blockquote({ children }) {
            return (
              <blockquote className="my-1.5 border-l-2 border-blue-500/40 pl-3 text-muted-foreground">
                {children}
              </blockquote>
            )
          },
          a({ href, children }) {
            return (
              <a
                href={href}
                target="_blank"
                rel="noreferrer noopener"
                className="text-blue-400 underline underline-offset-2 hover:text-blue-300"
              >
                {children}
              </a>
            )
          },
          strong({ children }) {
            return <strong className="font-semibold text-foreground">{children}</strong>
          },
          em({ children }) {
            return <em className="italic">{children}</em>
          },
          del({ children }) {
            return <del className="text-muted-foreground line-through">{children}</del>
          },
          hr() {
            return <hr className="my-2 border-border" />
          },
          table({ children }) {
            return (
              <div className="my-2 w-full overflow-x-auto">
                <table className="w-full border-collapse text-[11px]">{children}</table>
              </div>
            )
          },
          thead({ children }) {
            return <thead className="border-b border-border bg-secondary/40">{children}</thead>
          },
          th({ children }) {
            return <th className="whitespace-nowrap px-2 py-1.5 text-left font-medium">{children}</th>
          },
          td({ children }) {
            return <td className="border-t border-border/50 px-2 py-1.5 align-top">{children}</td>
          },
          img({ src, alt }) {
            return <img src={src} alt={alt || ''} className="my-1.5 max-w-full rounded-lg border border-border" />
          },
          input({ checked }) {
            return (
              <input
                type="checkbox"
                checked={!!checked}
                readOnly
                className="mr-1.5 align-middle accent-blue-500"
              />
            )
          },
        }}
      >
        {content}
      </ReactMarkdown>
    </div>
  )
})
