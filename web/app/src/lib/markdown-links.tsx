import type { ComponentProps } from "react";

/**
 * Links in the agent's replies (a deployed app, a pull request) open in a new
 * tab, so the session or transcript stays where it is.
 */
export const NEW_TAB_LINKS = {
  a: ({ node: _node, ...props }: ComponentProps<"a"> & { node?: unknown }) => <a {...props} target="_blank" rel="noreferrer noopener" />,
};
