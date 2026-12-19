"use client";

import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible";
import { cn } from "@/lib/utils";
import { type MarkState, WaveMark } from "@/components/WaveMark";
import { ChevronRightIcon } from "lucide-react";
import type { ComponentProps } from "react";
import { PANEL_MOTION } from "./motion";
import { Shimmer } from "./shimmer";

/**
 * The work behind a reply, as the Intelligence Hub draws it ("Worked for"):
 * one header over all of the reply's steps. While the reply is written the
 * header says so and the steps show under it; once done it is one quiet
 * line that says what was done, and a click shows the steps again, with a
 * rule under them before the answer.
 */
export type WorkProps = ComponentProps<typeof Collapsible>;

export const Work = ({ className, ...props }: WorkProps) => (
  <Collapsible className={cn("not-prose work", className)} {...props} />
);

export type WorkHeaderProps = {
  /** The reply is still being written. */
  working: boolean;
  /** The header's words while working ("Working…"). */
  workingText: string;
  /** What the steps did, once the reply is done. */
  summary: string;
  /**
   * The agent's ring, in the gutter beside the header, when this line is
   * the reply's current one: pi works, or the reply ended with no answer
   * under its steps. Left out, the ring is beside the answer.
   */
  mark?: MarkState;
  className?: string;
};

export const WorkHeader = ({ working, workingText, summary, mark, className }: WorkHeaderProps) => (
  <CollapsibleTrigger className={cn("work-head", className)}>
    {/* A current runs round the ring while pi works; the ring is still when the reply is done. */}
    {mark && <WaveMark className="wave-mark reply-mark" state={mark} />}
    {working ? (
      <Shimmer as="span" duration={1}>
        {workingText}
      </Shimmer>
    ) : (
      <span>{summary}</span>
    )}
    <ChevronRightIcon className="work-chevron" aria-hidden="true" />
  </CollapsibleTrigger>
);

export type WorkContentProps = ComponentProps<typeof CollapsibleContent>;

export const WorkContent = ({ className, children, ...props }: WorkContentProps) => (
  <CollapsibleContent className={cn(PANEL_MOTION, "work-content outline-none", className)} {...props}>
    <div className="work-steps">{children}</div>
  </CollapsibleContent>
);
