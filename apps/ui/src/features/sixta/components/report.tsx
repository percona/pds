import type { ReactNode } from "react";
import { CommandBlock } from "@/features/environments";
import { safeLink } from "@/lib/safe-link";
import { isIndexStatement } from "../findings";

type Block =
  | { type: "heading"; text: string }
  | { type: "paragraph"; text: string }
  | { type: "list"; ordered: boolean; items: string[] }
  | { type: "code"; text: string };

const fence = /^\s*```/;
const heading = /^\s{0,3}#{1,6}\s+(.*)$/;
const bullet = /^\s*[-*+]\s+(.*)$/;
const numbered = /^\s*\d+[.)]\s+(.*)$/;

/** Splits markdown into the few block kinds a report uses. */
function parseBlocks(markdown: string): Block[] {
  const lines = markdown.replace(/\r\n?/g, "\n").split("\n");
  const blocks: Block[] = [];
  let paragraph: string[] = [];

  const flush = () => {
    if (paragraph.length > 0) {
      blocks.push({ type: "paragraph", text: paragraph.join(" ") });
      paragraph = [];
    }
  };

  for (let index = 0; index < lines.length; index++) {
    const line = lines[index];

    if (fence.test(line)) {
      flush();
      const code: string[] = [];
      index++;
      while (index < lines.length && !fence.test(lines[index])) {
        code.push(lines[index]);
        index++;
      }
      blocks.push({ type: "code", text: code.join("\n").trim() });
      continue;
    }

    const title = heading.exec(line);
    if (title) {
      flush();
      blocks.push({ type: "heading", text: title[1].trim() });
      continue;
    }

    const item = bullet.exec(line) ?? numbered.exec(line);
    if (item) {
      flush();
      const ordered = numbered.test(line) && !bullet.test(line);
      const last = blocks[blocks.length - 1];
      if (last?.type === "list" && last.ordered === ordered) {
        last.items.push(item[1].trim());
      } else {
        blocks.push({ type: "list", ordered, items: [item[1].trim()] });
      }
      continue;
    }

    if (line.trim() === "") {
      flush();
      continue;
    }
    paragraph.push(line.trim());
  }
  flush();

  return blocks;
}

/**
 * Every quantifier is bounded: with an open-ended one, a long run of an opening
 * bracket costs time quadratic in its length, and the report is not ours.
 */
const inline = /(`[^`\n]{1,500}`|\*\*[^*\n]{1,200}\*\*|\[[^\]\n]{1,200}\]\([^)\s]{1,2000}\))/g;
const linkSyntax = /^\[([^\]]{1,200})\]\(([^)\s]{1,2000})\)$/;

/** The most report text rendered, so a report from a third party cannot freeze the tab. */
const maxReportLength = 64 * 1024;

/** The report up to the cap, cut at a line end when there is one, and whether it was cut. */
function limitReport(markdown: string): { text: string; shortened: boolean } {
  if (markdown.length <= maxReportLength) {
    return { text: markdown, shortened: false };
  }
  const head = markdown.slice(0, maxReportLength);
  const lineEnd = head.lastIndexOf("\n");

  return { text: lineEnd > 0 ? head.slice(0, lineEnd) : head, shortened: true };
}

/**
 * Code, bold and https links. Everything else is text, and so is a link to
 * any other scheme: React escapes every string, so nothing here is HTML.
 */
function renderInline(text: string): ReactNode[] {
  return text.split(inline).map((part, index) => {
    if (part.startsWith("`") && part.endsWith("`") && part.length > 1) {
      return (
        <code key={index} className="rounded-md bg-muted px-1 py-0.5 font-mono text-xs">
          {part.slice(1, -1)}
        </code>
      );
    }
    if (part.startsWith("**") && part.endsWith("**") && part.length > 4) {
      return <strong key={index}>{part.slice(2, -2)}</strong>;
    }
    const link = linkSyntax.exec(part);
    const href = link ? safeLink(link[2]) : undefined;
    if (link && href) {
      return (
        <a
          key={index}
          href={href}
          target="_blank"
          rel="noreferrer"
          className="rounded-md font-medium text-primary hover:underline focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
        >
          {link[1]}
        </a>
      );
    }

    return part;
  });
}

/**
 * A Sixta report. It is markdown from a third party, so it is parsed here into
 * React elements and never set as HTML. A code block appears only when it is an
 * index statement, as a copyable block: any other statement stays out, because
 * PDS manages settings through the operator and runs nothing for the reader.
 */
export function Report({ markdown }: { markdown: string }) {
  const { text, shortened } = limitReport(markdown);
  const blocks = parseBlocks(text);

  return (
    <div className="space-y-3 text-sm" data-testid="sixta-report">
      {blocks.map((block, index) => {
        switch (block.type) {
          case "heading":
            return (
              <h4 key={index} className="pt-1 text-sm font-semibold">
                {renderInline(block.text)}
              </h4>
            );
          case "paragraph":
            return <p key={index}>{renderInline(block.text)}</p>;
          case "list": {
            const List = block.ordered ? "ol" : "ul";

            return (
              <List
                key={index}
                className={`space-y-1 pl-5 ${block.ordered ? "list-decimal" : "list-disc"}`}
              >
                {block.items.map((item, position) => (
                  <li key={position}>{renderInline(item)}</li>
                ))}
              </List>
            );
          }
          case "code":
            return isIndexStatement(block.text) ? (
              <CommandBlock
                key={index}
                command={block.text}
                label="Copy statement"
                copied="Statement copied"
              />
            ) : null;
        }
      })}
      {shortened ? (
        <p className="text-xs text-muted-foreground">
          This report is long, so only the first part is shown.
        </p>
      ) : null}
    </div>
  );
}
