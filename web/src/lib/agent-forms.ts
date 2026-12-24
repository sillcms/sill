// WebMCP's declarative attributes: a browser that supports them offers the
// form to an in-browser agent as a tool, and other browsers ignore them. The
// form stays an ordinary labelled <form> either way.

/**
 * For the search <form>. toolautosubmit lets the agent run the search without
 * a click from the visitor, which is safe because it only opens the results.
 */
export const searchFormTool = {
  toolname: "search_site",
  tooldescription: "Search this site's published pages and posts and open the results page.",
  toolautosubmit: true,
};

/** For the search text <input>, with the limits the search API sets. */
export const searchQueryParam = {
  toolparamdescription: "Words to look for: at most 12 words and 200 characters. Fewer words match more pages.",
};
