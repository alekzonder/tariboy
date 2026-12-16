const CONSOLE =
  /^\/(?:$|tasks$|inbox$|activity$|metrics(?:$|\/)|agents\/|servers\/|modules(?:$|\/)|library(?:$|\/)|settings(?:$|\/))/;

/** Whether the path is a console page: the sidebar, its toggle and the
 *  global search belong there. */
export function sidebarRoute(pathname: string): boolean {
  return CONSOLE.test(pathname);
}
