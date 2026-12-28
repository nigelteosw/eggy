import { useEffect, useState } from "react";

// isEdgeSwipe recognises the gesture that opens the sidebar on a phone: it
// starts within a finger's width of the left edge, moves right well past a tap,
// and stays mostly horizontal so a scroll is not taken for it.
export function isEdgeSwipe(start: { x: number; y: number }, end: { x: number; y: number }): boolean {
  const dx = end.x - start.x;
  const dy = Math.abs(end.y - start.y);
  return start.x <= 24 && dx >= 60 && dy <= dx / 2;
}

// below is how much of the layout lies under the visible frame: what the
// keyboard covers. A bar or sheet fixed to the bottom of the layout sits that
// much higher (--keyboard-inset in index.css).
export type Frame = { height: number; top: number; below: number; keyboard: boolean };

// A visual viewport this much shorter than the layout is the keyboard, not the
// browser's own toolbar, which is smaller and comes and goes while scrolling.
const KEYBOARD_MIN_HEIGHT = 150;

// visibleFrame is where the app should sit: as tall as the visual viewport
// shows (less when the keyboard is up) and as far down the page as it is.
// iOS opens the keyboard over a layout that keeps its full height and pans
// the visual viewport down to the focused field, so a root sized right but
// left at the top of the page is seen from partway down: the composer near
// the top of the screen and empty page below it. Without a visual viewport
// the layout height is the answer. keyboard says whether the keyboard has
// taken the bottom of the screen, when the page drops the home-indicator
// inset that the keyboard covers.
export function visibleFrame(visual: { height: number; pageTop: number } | undefined, layout: number): Frame {
  if (!visual) return { height: layout, top: 0, below: 0, keyboard: false };
  const top = Math.max(0, visual.pageTop);
  return { height: visual.height, top, below: Math.max(0, layout - visual.height - top), keyboard: visual.height < layout - KEYBOARD_MIN_HEIGHT };
}

// useVisibleFrame tracks visibleFrame as the keyboard opens, closes and the
// visual viewport pans. Viewport units (dvh) follow none of that on iOS, so
// the root is placed in pixels from here instead.
export function useVisibleFrame(): Frame | undefined {
  const [frame, setFrame] = useState<Frame | undefined>(undefined);
  useEffect(() => {
    const visual = window.visualViewport;
    if (!visual) return;
    const update = () =>
      setFrame((current) => {
        const next = visibleFrame(visual, window.innerHeight);
        return current && current.height === next.height && current.top === next.top && current.below === next.below && current.keyboard === next.keyboard ? current : next;
      });
    update();
    visual.addEventListener("resize", update);
    visual.addEventListener("scroll", update);
    return () => {
      visual.removeEventListener("resize", update);
      visual.removeEventListener("scroll", update);
    };
  }, []);
  // The browser scrolls to the focused field before the app is resized to the
  // space the keyboard left, which then hides the field again below the edge.
  // So once the new size is drawn the field is brought back into view. A
  // terminal's hidden input is not where its cursor is, and places itself.
  useEffect(() => {
    if (!frame?.keyboard) return;
    const field = document.activeElement;
    if (field?.matches("input, textarea, select") && !field.closest(".xterm")) field.scrollIntoView({ block: "nearest" });
  }, [frame?.keyboard, frame?.height]);
  return frame;
}

// revealMenu is the ref of a menu that opens under its control inside a
// scrolling page: near the bottom of the screen the menu would open past the
// edge, so the page scrolls just far enough to show it.
export function revealMenu(menu: HTMLElement | null): void {
  menu?.scrollIntoView({ block: "nearest" });
}

// useMediaQuery follows one CSS media query, true while it matches.
export function useMediaQuery(query: string): boolean {
  const [matches, setMatches] = useState(() => typeof window === "undefined" || window.matchMedia(query).matches);
  useEffect(() => {
    const list = window.matchMedia(query);
    const update = () => setMatches(list.matches);
    update();
    list.addEventListener("change", update);
    return () => list.removeEventListener("change", update);
  }, [query]);
  return matches;
}

// useWide reports whether the window is at Tailwind's md breakpoint or wider,
// where a popup has room around it. It follows the window as it is resized.
export function useWide(): boolean {
  return useMediaQuery("(min-width: 768px)");
}
