# 반복 개발 검사

`DVA_BASE=origin/develop dva ci dev`는 기존 영향 선택기로 변경 패키지와 역방향 테스트
의존성을 고른 뒤 CLI build와 선택 패키지 vet을 실행한다. 기준 ref는 명시해야 한다.
시간 예산은 초기 정책값이며 측정한 성능 보장은 아니다.

선택기는 커밋된 변경, staged, unstaged, untracked 입력을 포함한다. 삭제·이름 변경,
공용 설정·검사기·알 수 없는 입력, 느린 integration 패키지가 포함되면 좁은 검사를 실행하지
않고 전체 검사 필요 상태로 끝난다. 이 결과는 통과가 아니다. 이 프로파일 자체를 수정할
때도 전체 검사를 요구한다.

`make verify-static`은 같은 정적 검사 진입점이다. `make verify-dev`는 build, vet과
영향 테스트를 실행하고 `make verify-affected`는 테스트만 실행한다.
개발 검사는 소스를 포맷하거나 도구를 설치하지 않는다. 필요한 도구·의존성은 검사 전에 준비한다.

`dev` 성공은 `commit`이나 `full` 성공을 대신하지 않는다. 기존 커밋 전 보안·린트 검사와
통합 전 `make verify-full` 계약은 그대로 적용한다. CI 실행 ID·시간·선택 범위를 근거로
남기며, 비교 측정 전에는 속도 개선 수치를 주장하지 않는다.

## CE parity 테스트 퇴역 — 2026-11-06

제품의 도구 비의존 개발 결정에 따라 설치된 CE를 실행하던 선택적
`test-parity` target과 전용 테스트·golden fixture를 제거했다. Make 도움말과
lint의 parity build tag도 정리했다. 과거 설계·채택·검증 기록은 Git 이력과
기존 문서에 보존하며 현재 실행 명령으로 사용하지 않는다.

이후 2026-12-05에 ADR-0083에 따라 `gz-git run` lifecycle과 CE 상태 가져오기
(`import-ce`), `observe`의 CE 집계도 제거했다. lifecycle은 task-manager가 소유하고
gz-git은 통합 provider(`integrate`)만 맡는다. 기본 quality gate의 검사 명령과
보안·커버리지 기준은 변경하지 않는다. 삭제와 Make 변경은 영향 선택기에 의해
full 검증 대상으로 판정되므로 통합 전에 `make verify-full`을 실행한다.
