# `gz-git integrate capabilities` 계약

gz-git을 통합 provider로 쓰는 작업 런타임은 도움말 문구를 파싱하지 않고 이 문서로
지원 기능을 확인한다. gz-git은 어떤 소비자도 알지 않는다.

```console
$ gz-git integrate capabilities --json
{"schema":"gz-git.integrate-capabilities/v1","version":"0.16.1",
 "operations":["cleanup",...,"provision siblings acquire",...,"run"],
 "flags":{"run":["--controller-config",...,"--target"],...}}
```

| 필드         | 뜻                                                                                                                                                                                                                                   |
| ------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `schema`     | 항상 `gz-git.integrate-capabilities/v1`. 문서 모양이 호환되지 않게 바뀔 때만 올린다.                                                                                                                                                 |
| `version`    | 이 바이너리의 gz-git 버전.                                                                                                                                                                                                           |
| `operations` | `gz-git integrate` 아래 모든 깊이의 사용 가능한 명령. 공백으로 이은 경로(`run`, `provision siblings acquire`)로 쓰고 정렬한다. 하위 명령을 묶는 그룹 명령(`provision`, `provision siblings`)도 포함한다. `capabilities` 자신은 제외. |
| `flags`      | 명령별 보이는 local flag(`--이름`), 정렬. 키는 `operations`의 경로와 같다. `--help`·숨은 flag는 제외.                                                                                                                                |

값은 cobra 명령 정의에서 생성하므로 바이너리가 실제로 받는 것과 항상 같다.
연산·flag 추가는 v1 안에서 이뤄지고, 제거나 의미 변경은 breaking change다.
소비자는 `schema`가 다르면 추측하지 말고 오류로 멈춘다.

`operations`의 `run`은 하위 명령 `run`이다. 최상위 `run` 그룹은 ADR-0083으로 삭제됐다.
