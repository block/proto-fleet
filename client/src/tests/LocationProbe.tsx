import { useLocation } from "react-router-dom";

/**
 * Shows the path and the query string of the current router location, so that a
 * test can make sure where a component navigated. Find it with the test ID
 * `location-probe`.
 */
export const LocationProbe = () => {
  const location = useLocation();
  return <div data-testid="location-probe">{`${location.pathname}${location.search}`}</div>;
};
