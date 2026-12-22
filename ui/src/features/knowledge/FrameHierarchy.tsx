import { useMemo } from 'react'
import { Link } from 'react-router'
import type { FrameSummary } from '../../api'
import { buildHierarchy, layout, NODE_H, NODE_W, path } from './hierarchy'

/** "a", "a and b", "a, b and c". */
function and(names: string[]): string {
  return names.length < 2 ? (names[0] ?? '') : `${names.slice(0, -1).join(', ')} and ${names[names.length - 1]}`
}

/** The Frames as a drawing of what inherits from what: parents above, lines down to the Frames that inherit from them. */
export function FrameHierarchy({ frames }: { frames: FrameSummary[] }) {
  const { placed, edges, width, height } = useMemo(() => layout(buildHierarchy(frames)), [frames])
  return (
    <div className="fr-graph">
      <div role="group" aria-label="Frame hierarchy" className="fr-graph-canvas" style={{ width, height }}>
        <svg className="fr-graph-lines" width={width} height={height} aria-hidden="true">
          {edges.map((e) => (
            <path key={`${e.child}>${e.parent}`} d={path(e.points)} />
          ))}
        </svg>
        {[...placed.values()]
          .filter((n) => !n.waypoint)
          .map((n) => (
          <div key={n.id} className="fr-node-slot" data-level={n.level} style={{ left: n.x, top: n.y, width: NODE_W, height: NODE_H }}>
            {n.external ? (
              <div className="fr-node external" title={n.id.replace(/^ext:/, '')}>
                <span className="fr-node-name">{n.name}</span>
                <span className="fr-node-note">Not one you can read</span>
              </div>
            ) : (
              <Link
                className="fr-node"
                to={`/knowledge/frames/${encodeURIComponent(n.name)}`}
                aria-label={`${n.name}, version ${n.version}${n.parents.length ? `, inherits from ${and(n.parents)}` : ''}`}
              >
                <span className="fr-node-name">{n.name}</span>
                <span className="fr-node-version">v{n.version}</span>
              </Link>
            )}
          </div>
        ))}
      </div>
    </div>
  )
}
