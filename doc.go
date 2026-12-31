// Package golocalfixloop runs the checks of a repository and, while they fail, asks a local Ollama
// model for fixes. Only files in an explicit list may change, the number of rounds and the total time
// are capped, and the report has the time and the generation speed of every round.
//
// The entry point is Run. See the README for command-line usage.
package golocalfixloop
