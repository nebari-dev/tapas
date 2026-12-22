/** A tool's name in words, without its service's name in front: notion-create-pages in notion is "Create pages". */
export function actionName(tool: string, slug?: string): string {
  let t = tool
  if (slug && t.toLowerCase().startsWith(slug.toLowerCase()) && /[-_]/.test(t.charAt(slug.length))) t = t.slice(slug.length + 1)
  const words = t.replace(/[-_]+/g, ' ').trim()
  return words.charAt(0).toUpperCase() + words.slice(1)
}
