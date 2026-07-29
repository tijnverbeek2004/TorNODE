from dataclasses import dataclass


@dataclass(frozen=True, slots=True)
class Transaction:
    sender: str
    recipient: str
    amount: int
    nonce: int
    signature: str | None = None

    def hash(self) -> str:
        raise NotImplementedError

    def is_valid(self) -> bool:
        raise NotImplementedError
