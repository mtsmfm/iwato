# 0057. A worker's tier is its source's own

- Status: Accepted
- Date: 2027-01-01

## Context

Whether unpublished data may go to a rented machine depends on who runs it. RunPod and Vast.ai both have a "Secure Cloud", but the certificates they ask for and what they promise differ, and Vast.ai's own pages do not agree. EC2 has no such class, and the owner's own machine would not be in it.

One flag for all sources (`secure_cloud`) was not chosen: Iwato would be deciding that these are alike, and hide where they are not.

## Decision

- Offers and workers have a `tier`, named by the source and its own class: `runpod/secure`, `runpod/community`, `vast/datacenter`, `vast/verified`. A need may list the `tiers` it takes; an unknown name is refused
- The workers' guide says of each what the source checks and promises, with a link
- Iwato does not judge which is safe enough: the owner says what may go where

## Consequences

- A new source adds its names
- Vast.ai's answers tell the tier by `hosting_type`, which it does not document. On 2027-01-01 it was 1 for all offers of its documented `datacenter` condition and 0 for the rest
- The tier is a source's word, not a protection, and nothing keeps an agent from renting elsewhere. A limit per sandbox, set by the owner, is open
