import React, { createContext, useContext } from "react";
import { StatusIcon } from "./status-icon";
import "./press-icon.css";

// PressIcon is the icon of a button that sends a request (use-press.js):
// while the request waits, a ring turns in its place, in its colour and size.
export const PressIcon = ({ busy, size, children }) =>
  busy ? <StatusIcon className="press-icon" state="busy" size={size} /> : children;

// Where the new terminal that is on its way was asked for: the
// data-terminal-location of the button its menu opened under, "" for none.
export const NewTerminalAt = createContext("");
export function NewTerminalIcon({ location, size, children }) {
  return <PressIcon busy={useContext(NewTerminalAt) === location} size={size}>{children}</PressIcon>;
}
